#!/usr/bin/env bash
# Disposable Linux Docker host only. Pass a trusted, already loaded server
# tag, optionally followed by a second tag for the initial installation.
set -euo pipefail
umask 077
[[ $# == 1 || $# == 2 ]] || { echo 'Usage: bash scripts/test-prebuilt.sh NEW_SERVER_TAG [OLD_SERVER_TAG]' >&2; exit 2; }
for ref in "$@"; do
  [[ $ref =~ ^[a-zA-Z0-9][a-zA-Z0-9._:/@-]*$ ]] || exit 2
done
repo=$(cd "$(dirname "$0")/.." && pwd)
client=$(type -P docker)
project="fpoffline$(python3 -I -c 'import secrets; print(secrets.token_hex(12))')"
image="$project-forgepilot:latest"
tmp=$(mktemp -d /tmp/forgepilot-prebuilt.XXXXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp"/{bin,home,scripts}
# No inherited .env, registry credentials, Docker context or source tree.
cp "$repo/compose.yaml" "$tmp/"
cp "$repo"/scripts/{deploy.sh,maintenance.py,state-fields.json} "$tmp/scripts/"
cd "$tmp"
isolated() {
  env -i HOME="$tmp/home" PATH="$tmp/bin:$PATH" DOCKER_HOST=unix:///var/run/docker.sock \
    COMPOSE_PROJECT_NAME="$project" FORGEPILOT_PORT=0 FP_DOCKER="$client" "$@"
}
local_docker() { isolated "$client" "$@"; }
compose() { local_docker compose -f compose.yaml "$@"; }
deploy() { isolated sh scripts/deploy.sh demo "$@"; }
image_id() { local_docker image inspect -f '{{.Id}}' "$1"; }
target=$(image_id "$1")
original=$(image_id "${2:-$1}")
[[ $target =~ ^sha256:[a-f0-9]{64}$ && $original =~ ^sha256:[a-f0-9]{64}$ ]]
# Never give a dangling image its only tag and later delete it in cleanup.
for source in "$target" "$original"; do
  [[ $(local_docker image inspect -f '{{len .RepoTags}}' "$source") =~ ^[1-9][0-9]*$ ]]
done
rollback="forgepilot-rollback:${original#sha256:}"

# Refuse collisions before taking responsibility for any Docker resources.
# In particular, rollback tags are global to this daemon, not the project.
available() {
  local found
  found=$(local_docker "$@") || return 1
  [[ -z $found ]] || { echo 'Existing prebuilt test resource, refusing to reuse it.' >&2; return 1; }
}
available ps -aq --filter "label=com.docker.compose.project=$project"
available ps -aq --filter "name=$project-"
available volume ls -q --filter "name=$project"
available network ls -q --filter "name=$project"
available image ls -q --filter "reference=$image"
available image ls -q --filter "reference=$rollback"

cleanup() {
  local result=$? tag current
  set +e
  compose down --volumes --remove-orphans >/dev/null || result=1
  for tag in "$image" "$rollback"; do
    if [[ $tag == "$rollback" && ! -e rollback-created ]]; then continue; fi
    if current=$(image_id "$tag" 2>/dev/null); then
      if [[ $current == "$original" || ( $tag == "$image" && $current == "$target" ) ]]; then
        local_docker image rm --no-prune "$tag" >/dev/null || result=1
      else
        echo 'Image tag changed outside this test, leaving it intact.' >&2
        result=1
      fi
    fi
  done
  cd /
  rm -rf -- "$tmp" || result=1
  exit "$result"
}
trap cleanup EXIT

# Forward the real deployment commands, but fail closed if an offline path
# ever asks to pull or build. The probe overlay is supplied on stdin.
cat >bin/docker <<'SH'
#!/usr/bin/env bash
set -euo pipefail
case " $* " in
  *' build '*|*' --build '*|*' pull '*) echo 'Unexpected build or pull' >&2; exit 1 ;;
  ' compose '*' run '*)
    [[ " $* " == *' -f - run '* && " $* " == *' --pull never '* ]] ;;
  ' compose '*' create '*|' compose '*' up '*)
    [[ " $* " == *' --no-build '* && " $* " == *' --pull never '* ]] ;;
  ' run '*) [[ " $* " == *' --pull=never '* ]] ;;
  ' image tag '*)
    [[ $4 == "forgepilot-rollback:${3#sha256:}" ]]
    previous=$("$FP_DOCKER" image ls -q --filter "reference=$4")
    [[ -z $previous ]]
    "$FP_DOCKER" "$@"
    : >rollback-created
    exit 0 ;;
esac
exec "$FP_DOCKER" "$@"
SH
chmod 700 bin/docker

reject() {
  local expected=$1
  shift
  if deploy "$@" >refusal 2>&1; then echo 'Unsafe prebuilt operation succeeded' >&2; exit 1; fi
  grep -Fq "$expected" refusal
}
# No doctor, build or pull may substitute for a missing local image.
reject 'Local forgepilot image missing' doctor --prebuilt
[[ ! -e .env && ! -e backups ]]
available image ls -q --filter "reference=$image"
available volume ls -q --filter "name=$project"
available ps -aq --filter "label=com.docker.compose.project=$project"
local_docker image tag "$original" "$image"
# Reproduce an interrupted first install. No service may be started by the
# diagnostic. A repeated up cannot overwrite the controller or its volume.
isolated env FORGEPILOT_TOKEN=local-disposable-fixture-for-create "$client" compose -f compose.yaml create --no-build --pull never --no-recreate
prepared=$(compose ps --all -q forgepilot)
[[ -n $prepared && $(local_docker inspect -f '{{.State.Status}}' "$prepared") == created ]]
reject 'Controller created but never started' up --prebuilt
grep -Fq 'FORGEPILOT_PORT' refusal
grep -Fq 'without prior data' refusal
grep -Fq 'demo status' refusal
grep -Fq 'demo down' refusal
grep -Fq 'demo up --prebuilt' refusal
[[ $(compose ps --all -q forgepilot) == "$prepared" && $(local_docker inspect -f '{{.State.Status}}' "$prepared") == created ]]
deploy status | grep -i 'created' >/dev/null
deploy down
deploy up --prebuilt
[[ $(stat -c %a .env) == 600 ]]
grep -Eq '^FORGEPILOT_TOKEN=[a-f0-9]{64}$' .env
cp .env original.env

exercise() {
  local addr
  addr=$(compose port forgepilot 8080)
  [[ $addr =~ ^127\.0\.0\.1:([1-9][0-9]{0,4})$ ]]
  isolated python3 -I -B - "$1" "${addr##*:}" <<'PY'
import hashlib
import http.client
import json
import sys
import time
from pathlib import Path

phase, port = sys.argv[1:]
token = dict(row.split("=", 1) for row in Path(".env").read_text().splitlines())["FORGEPILOT_TOKEN"]

def request(path, data=None):
    connection = http.client.HTTPConnection("127.0.0.1", int(port), timeout=10)
    headers = {"Content-Type": "application/json"}
    if path.startswith("/api/"):
        headers["Authorization"] = "Bearer " + token
    connection.request("POST" if data is not None else "GET", path,
                       None if data is None else json.dumps(data), headers)
    response = connection.getresponse()
    body = response.read()
    connection.close()
    assert response.status == 200 and token.encode() not in body, (path, response.status)
    return json.loads(body)

for path in ("/healthz", "/readyz"):
    assert request(path)["status"] == "ok"
state = request("/api/v1/state")
assert state["mode"] == "demo" and not state["storage_fault"]
if phase == "seed":
    assert not state["paused"] and not state["tasks"]
    request("/api/v1/scan", {"repo": "demo/checkout", "source": "duplicate"})
    deadline = time.monotonic() + 45
    while True:
        state = request("/api/v1/state")
        task, = state["tasks"]
        if task["status"] == "pr_open" and state["running"] == 0:
            break
        assert task["status"] != "failed" and time.monotonic() < deadline
        time.sleep(.5)
elif phase == "pause":
    assert not state["paused"]
    request("/api/v1/pause", {"paused": True})
    state = request("/api/v1/state")
if phase != "seed":
    assert state["paused"] and not state["running"]
task, = state["tasks"]
assert task["source"] == "duplicate" and task["status"] == "pr_open" and task["diff"] and not task["pr_url"]
assert task["agent_calls"] and all(c["status"] == "simulated" and c["cost_usd"] == 0 for c in task["agent_calls"])
fingerprint = hashlib.sha256(json.dumps(task, sort_keys=True).encode()).hexdigest()
proof = Path("task.sha256")
if phase == "seed":
    proof.write_text(fingerprint)
else:
    assert proof.read_text() == fingerprint
PY
}

container=$(compose ps -q forgepilot)
[[ -n $container && $(local_docker inspect -f '{{.Image}}' "$container") == "$original" ]]
exercise seed
[[ $(image_id "$image") == "$original" ]]
if [[ $original != "$target" ]]; then local_docker image tag "$target" "$image"; fi
reject 'Existing deployment' up --prebuilt
grep -Fq 'All services are running and healthy' refusal
grep -Fq 'demo upgrade --prebuilt' refusal
reject 'Pause scheduling' upgrade --prebuilt
[[ $(compose ps -q forgepilot) == "$container" && ! -e backups ]]
exercise pause
deploy upgrade --prebuilt
active=$(compose ps -q forgepilot)
[[ -n $active && $active != "$container" && $(local_docker inspect -f '{{.Image}}' "$active") == "$target" ]]
[[ -e rollback-created && $(image_id "$rollback") == "$original" ]]
[[ -s backups/rollback-"$project"-demo.json ]]
backup=(backups/demo-*.json)
[[ ${#backup[@]} == 1 && -s ${backup[0]} ]]
deploy verify "${backup[0]}"
cmp -s .env original.env
exercise upgraded
[[ $(image_id "$1") == "$target" && $(image_id "${2:-$1}") == "$original" ]]
echo 'Prebuilt offline demo install, upgrade protection, simulated task and backup verified.'
