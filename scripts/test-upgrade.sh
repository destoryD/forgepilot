#!/usr/bin/env bash
# Exercise the real Linux upgrade without inheriting a deployment's .env or Docker context.
set -euo pipefail
umask 077
baseline=${1:?usage: bash scripts/test-upgrade.sh PATH_TO_1.5_CHECKOUT}
repo=$(cd "$(dirname "$0")/.." && pwd)
[[ $(git -C "$baseline" rev-parse HEAD) == c0efffa56e334fa7d34ddead93fe463f6f8d1061 ]] ||
  { echo 'Expected the pinned ForgePilot 1.5.0 checkout' >&2; exit 1; }

tmp=$(mktemp -d /tmp/forgepilot-upgrade.XXXXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp"/{old,new,home}
archive() {
  git -C "$1" archive HEAD -- .dockerignore Dockerfile go.mod cmd internal \
    compose.yaml scripts/deploy.sh scripts/maintenance.py | tar -xf - -C "$2"
}
archive "$baseline" "$tmp/old"
archive "$repo" "$tmp/new"
project="fpupgrade$(python3 -I -c 'import secrets; print(secrets.token_hex(12))')"
# maintenance.py tags rollback images by content ID, not by project.
printf '\nLABEL forgepilot.upgrade.test="%s"\n' "$project" >> "$tmp/old/Dockerfile"

isolated() {
  env -i PATH="$PATH" HOME="$tmp/home" COMPOSE_PROJECT_NAME="$project" FORGEPILOT_PORT=0 "$@"
}
compose() { isolated docker compose -f compose.yaml "$@"; }
deploy() { isolated sh scripts/deploy.sh demo "$@"; }
image_id() { isolated docker inspect -f '{{.Image}}' "$(compose ps -q forgepilot)"; }

cd "$tmp/old"
image="$project-forgepilot:latest"
existing=$(isolated docker ps -aq --filter "label=com.docker.compose.project=$project")
[[ -z $existing ]] || exit 1
for resource in "image $image" "volume ${project}_data" "network ${project}_default"; do
  if isolated docker "${resource%% *}" inspect "${resource#* }" >/dev/null 2>&1; then
    echo 'Unexpected pre-existing upgrade test resource' >&2
    exit 1
  fi
done
cleanup() {
  local result=$?
  set +e
  compose down --volumes || result=1
  for ref in "$image" "${rollback:-}"; do
    if [[ -n $ref ]] && isolated docker image inspect "$ref" >/dev/null 2>&1; then
      isolated docker image rm "$ref" >/dev/null || result=1
    fi
  done
  cd /
  rm -rf -- "$tmp" || result=1
  exit "$result"
}
trap cleanup EXIT

exercise() {
  local address
  address=$(compose port forgepilot 8080)
  [[ $address =~ ^127\.0\.0\.1:([1-9][0-9]{0,4})$ ]]
  isolated python3 -I - "$1" "${address##*:}" <<'PY'
import http.client
import json
from pathlib import Path
import sys

phase, port = sys.argv[1:]
root = dict(line.split("=", 1) for line in Path(".env").read_text().splitlines())["FORGEPILOT_TOKEN"]
proof = Path("../proof.json")

def api(path, data=None, token=root):
    conn = http.client.HTTPConnection("127.0.0.1", int(port), timeout=10)
    conn.request("GET" if data is None else "POST", "/api/v1/" + path,
                 None if data is None else json.dumps(data),
                 {"Authorization": "Bearer " + token, "Content-Type": "application/json"})
    response = conn.getresponse()
    assert response.status == 200, (path, response.status)
    return json.load(response)

labels = ["upgrade", "QA"]
if phase == "seed":
    assert api("settings")["runtime"]["version"] == "1.5.0"
    api("pause", {"paused": True})
    issued = api("access/tokens", {"name": "migration", "role": "operator", "days": 1})
    key = issued["token"]
    api("tasks", {"repo": "demo/checkout", "title": "Keep this task", "description": "test"}, key)
    task, = api("state", token=key)["tasks"]
    api("tasks/" + task["id"] + "/pause", {}, key)
    api("tasks/" + task["id"] + "/labels", {"labels": labels}, key)
    proof.write_text(json.dumps([key, issued["entry"]["id"], task["id"]]))

key, actor_id, task_id = json.loads(proof.read_text())
actor = api("access/me", token=key)
assert actor["id"] == actor_id and actor["role"] == "operator"
if phase == "seed":
    assert "scope" not in actor
else:
    assert actor["scope"] == "all" and not actor.get("repositories")
state = api("state", token=key)
assert state["schema_version"] == (2 if phase == "seed" else 3)
assert state["mode"] == "demo" and state["paused"] and not state["storage_fault"]
task, = state["tasks"]
assert task["id"] == task_id and task["labels"] == labels
assert task["status"] == "queued" and task["paused"] and task["attempt"] == 0
PY
}

deploy up
exercise seed
previous=$(image_id)
[[ $previous =~ ^sha256:[0-9a-f]{64}$ ]]
tag="forgepilot-rollback:${previous#sha256:}"
if isolated docker image inspect "$tag" >/dev/null 2>&1; then exit 1; fi
rollback=$tag
cp .env "$tmp/new/.env"
cd "$tmp/new"
deploy upgrade
current=$(image_id)
[[ $current != "$previous" ]]
exercise upgraded
backup=(backups/demo-*.json)
[[ ${#backup[@]} == 1 ]]
deploy verify "${backup[0]}"
compose exec -T forgepilot cat /var/lib/forgepilot/demo.json.v2.bak | cmp - "${backup[0]}"

# Both the deployment guard and the actual old binary must reject schema 3.
if deploy rollback >"$tmp/rollback.log" 2>&1; then exit 1; fi
grep -Fq 'Schema mismatch.' "$tmp/rollback.log"
[[ $(image_id) == "$current" ]]
exercise upgraded
old_check() {
  isolated docker run --rm -i --network=none --read-only --pull=never \
    --cap-drop=ALL --security-opt=no-new-privileges "$rollback" -check-state demo
}
old_check <"${backup[0]}"
compose exec -T forgepilot cat /var/lib/forgepilot/demo.json >"$tmp/upgraded.json"
if old_check <"$tmp/upgraded.json" >"$tmp/check.log" 2>&1; then exit 1; fi
grep -Fq 'unsupported state schema 3' "$tmp/check.log"
echo 'ForgePilot 1.5 upgrade and cross-schema rollback guards passed.'
