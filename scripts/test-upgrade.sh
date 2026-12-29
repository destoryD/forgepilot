#!/usr/bin/env bash
# Exercise the real Linux upgrade without inheriting a deployment's .env or Docker context.
set -euo pipefail
umask 077
baseline=${1:?usage: bash scripts/test-upgrade.sh PATH_TO_PINNED_CHECKOUT}
repo=$(cd "$(dirname "$0")/.." && pwd)
case "$(git -C "$baseline" rev-parse HEAD)" in
  c0efffa56e334fa7d34ddead93fe463f6f8d1061) release=1.5.0; schema=2 ;;
  ffa8fa245238c15bf802dbd6853e00319f89ac25) release=1.8.0; schema=3 ;;
  a1a4600be4ceb08c8c04f96367d0652d8710b693) release=1.11.0; schema=4 ;;
  8246be75e0b20136a90df662f89104881f22ac7e) release=1.12.0; schema=4 ;;
  2b369a256bd36e7fdf4eb483eee1938fe7d602bc) release=1.14.0; schema=5 ;;
  74230df0602c5aeafd658b32595afc957fa0b831) release=1.15.0; schema=5 ;;
  e464a8147bd62b91c0bceb19cb46d5b5b1925823) release=1.16.0; schema=6 ;;
  cdbf40b834d0ef24ed92e22e6c258bab19094e64) release=1.17.0; schema=6 ;;
  815a7de32d5a98f2ed2211b3a444864292a123dc) release=1.18.0; schema=7 ;;
  10b2d69d01365c69de393fa0d110b3e507f139a4) release=1.19.0; schema=8 ;;
  50401158b21c7a82a0cb13e311637d5c6d00828d) release=1.20.0; schema=8 ;;
  946dfd0582c982d37c35fba0c51504c4a7298b03) release=1.21.0; schema=9 ;;
  *) echo 'Expected a pinned ForgePilot release listed in scripts/test-upgrade.sh' >&2; exit 1 ;;
esac

tmp=$(mktemp -d /tmp/forgepilot-upgrade.XXXXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp"/{old,new,home}
archive() {
  git -C "$1" archive HEAD -- .dockerignore Dockerfile go.mod cmd internal \
    compose.yaml scripts | tar -xf - -C "$2"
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
saved="$project-forgepilot:candidate"
runner="$project-runner:legacy"
existing=$(isolated docker ps -aq --filter "label=com.docker.compose.project=$project")
[[ -z $existing ]] || exit 1
for resource in "image $image" "image $saved" "image $runner" "volume ${project}_data" "network ${project}_default"; do
  if isolated docker "${resource%% *}" inspect "${resource#* }" >/dev/null 2>&1; then
    echo 'Unexpected pre-existing upgrade test resource' >&2
    exit 1
  fi
done
cleanup() {
  local result=$?
  set +e
  compose down --volumes || result=1
  for ref in "$image" "$saved" "$runner" "${rollback:-}" "${runner_rollback:-}"; do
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
  isolated python3 -I - "$1" "${address##*:}" "$release" "$schema" <<'PY'
import http.client
import json
from pathlib import Path
import secrets
import sys

phase, port, release, schema = sys.argv[1:]
schema = int(schema)
root = dict(line.split("=", 1) for line in Path(".env").read_text().splitlines())["FORGEPILOT_TOKEN"]
proof = Path("../proof.json")

def api(path, data=None, token=root, expected=200):
    conn = http.client.HTTPConnection("127.0.0.1", int(port), timeout=10)
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    conn.request("GET" if data is None else "POST", "/api/v1/" + path,
                 None if data is None else json.dumps(data), headers)
    response = conn.getresponse()
    assert response.status == expected, (path, response.status)
    body = response.read()
    conn.close()
    if expected == 200:
        return json.loads(body)

labels = ["upgrade", "QA"]
if phase in ("seed", "restored"):
    assert api("settings")["runtime"]["version"] == release
if phase == "seed":
    api("pause", {"paused": True})
    grant = {"name": "migration", "role": "operator", "days": 1}
    if schema >= 3:
        grant["repositories"] = ["demo/checkout"]
    issued = api("access/tokens", grant)
    key = issued["token"]
    api("tasks", {"repo": "demo/checkout", "title": "Keep this task", "description": "test"}, key)
    task, = api("state", token=key)["tasks"]
    api("tasks/" + task["id"] + "/pause", {}, key)
    api("tasks/" + task["id"] + "/labels", {"labels": labels}, key)
    proof.write_text(json.dumps([key, issued["entry"]["id"], task["id"]]))
if schema < 5 and phase == "migrated":
    assert api("users")["users"] == []
    invited = api("users", {"username": "migration", "name": "Migration", "role": "viewer", "scope": "all"})
    assert invited["user"]["status"] == "invited" and invited["invite_code"]
if schema < 5 and phase in ("migrated", "upgraded"):
    user, = api("users")["users"]
    assert user["username"] == "migration" and user["status"] == "invited"
if phase == "remigrated":
    assert api("users")["users"] == []
if phase in ("context-enabled", "context-history"):
    settings = api("settings")
    if phase == "context-enabled":
        api("settings", {"revision": settings["revision"], "values": {"workflow": {"goal_context_files": 4}}})
        assert api("settings")["config"]["workflow"]["goal_context_files"] == 4
    else:
        previous = settings["versions"][0]["id"]
        api("settings", {"revision": settings["revision"], "rollback": previous})
        assert not (api("settings")["config"].get("workflow") or {}).get("goal_context_files")
key, actor_id, task_id = json.loads(proof.read_text())
if schema >= 5:
    # All proof material stays under the private temporary directory and
    # outside both build contexts. Never put credentials in logs or argv.
    account = Path("../account.json")
    if phase == "seed":
        def invite(name):
            return api("users", {"username": name, "name": name, "role": "viewer",
                                 "repositories": ["demo/checkout"]})
        invited = invite("migration-member")
        login = {"username": "migration-member", "password": secrets.token_urlsafe(32)}
        api("auth/activate", {"invite_code": invited["invite_code"], "password": login["password"]}, None)
        account.write_text(json.dumps([login, invited["user"]["id"], invite("migration-pending")["invite_code"]]))
    login, member, pending = json.loads(account.read_text())
    if phase in ("restored", "remigrated"):
        assert api("users")["users"] == []
        api("auth/login", login, None, 401)
        api("auth/activate", {"invite_code": pending, "password": login["password"]}, None, 401)
    else:
        users = api("users")["users"]
        assert len(users) == 2 and {u["status"] for u in users} == {"active", "invited"}
        session = api("auth/login", login, None)["session"]
        actor = api("access/me", token=session)
        assert actor["id"] == member and actor["session"] and actor["role"] == "viewer"
        assert actor["scope"] == "selected" and actor["repositories"] == ["demo/checkout"]
    if release != "1.14.0" and phase == "seed":
        # Preserve both the active policy and the earlier revision.
        for limit in (3, 2):
            row = {"repo": "demo/checkout", "require_approval": True, "manual_ci": True, "max_files": limit}
            api("settings", {"revision": api("settings")["revision"], "values": {"repo_policies": [row]}})
    if release == "1.20.0":
        profile = {"rate_limit_retries": 1, "retry_delay_seconds": 4}
        if phase == "seed":
            api("settings", {"revision": api("settings")["revision"], "values": {"agents": {"reviewer": profile}}})
        assert api("settings")["config"]["agents"]["reviewer"] == profile
    policies = api("settings")["config"].get("repo_policies")
    if release != "1.14.0":
        row, = policies
        assert row["repo"] == "demo/checkout" and row["require_approval"] and row["manual_ci"] and row["max_files"] == 2
    else:
        assert not policies
if phase in ("restored", "remigrated"):
    # Explicit restore must never reactivate a possibly revoked token.
    api("access/me", token=key, expected=401)
    state = api("state")
else:
    actor = api("access/me", token=key)
    assert actor["id"] == actor_id and actor["role"] == "operator"
    if schema >= 3:
        assert actor["scope"] == "selected" and actor["repositories"] == ["demo/checkout"]
    elif phase == "seed":
        assert "scope" not in actor
    else:
        assert actor["scope"] == "all" and not actor.get("repositories")
    state = api("state", token=key)
assert state["schema_version"] == (schema if phase in ("seed", "restored") else 9)
assert state["mode"] == "demo" and state["paused"] and not state["storage_fault"]
assert "publication_proofs" not in state and "pr_bindings" not in state and "review_candidates" not in state
assert not state.get("restore_required") and "restore_review" not in state
task, = state["tasks"]
assert task["id"] == task_id and task["labels"] == labels
assert task["status"] == "queued" and task["paused"] and task["attempt"] == 0
PY
}

old_check() {
  isolated docker run --rm -i --network=none --read-only --pull=never \
    --cap-drop=ALL --security-opt=no-new-privileges "$rollback" -check-state demo
}

check_restored_registry() {
  compose exec -T forgepilot cat /var/lib/forgepilot/demo.json |
    isolated python3 -I -c '
import json, sys
from pathlib import Path
original = json.loads(Path(sys.argv[1]).read_bytes())
restored = json.loads(sys.stdin.buffer.read())
assert original["access"]["audit"] and restored["access"]["audit"] == original["access"]["audit"]
assert not restored["access"].get("tokens") and not restored["access"].get("users")
if sys.argv[2] != "1.14.0":
    settings = original["settings"]
    assert settings["values"]["repo_policies"]
    assert any((row["values"] or {}).get("repo_policies") for row in settings["history"])
    assert restored["settings"] == settings
' "${backup[0]}" "$release"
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
backup=(backups/demo-*.json)
[[ ${#backup[@]} == 1 ]]
deploy verify "${backup[0]}"
exercise migrated
if [[ $release == 1.21.0 ]]; then
  # Schema 9 did not change. The old checker accepts an unknown workflow
  # field, so exercise the same target with the new capability probe.
  container=$(compose ps -q forgepilot)
  for phase in context-enabled context-history; do
    exercise "$phase"
    compose exec -T forgepilot cat /var/lib/forgepilot/demo.json >"$tmp/context.json"
    old_check <"$tmp/context.json"
    isolated python3 -B -I - "$current" "$rollback" "$tmp/context.json" "$phase" <<'PY'
import runpy, sys
from pathlib import Path
ops = runpy.run_path("scripts/maintenance.py")
current, previous, path, phase = sys.argv[1:]
raw = Path(path).read_bytes()
state = ops["snapshot"](raw, "demo")
entries = list(ops["goal_context_records"](state))
assert entries == [("workflow", {"goal_context_files": 4}, None)]
active = state["settings"]["values"].get("workflow") or {}
assert ("goal_context_files" in active) == (phase == "context-enabled")
args = ("demo", raw, state, b'{"mode":"demo"}')
ops["validate_image"](current, *args)
try:
    ops["validate_image"](previous, *args)
except ValueError as error:
    assert "Cannot verify goal context support" in str(error)
else:
    raise AssertionError("1.21 silently accepted the new goal context field")
PY
    if deploy rollback >"$tmp/rollback.log" 2>&1; then exit 1; fi
    grep -Fq 'Online settings or their history changed' "$tmp/rollback.log"
    [[ $(compose ps -q forgepilot) == "$container" && $(image_id) == "$current" ]]
  done
  exercise upgraded
  deploy down
  deploy restore "${backup[0]}"
  deploy rollback
  [[ $(image_id) == "$previous" ]]
  check_restored_registry
  exercise restored
  deploy up
  exercise remigrated
  echo "ForgePilot $release same-schema goal context and settings history protection passed."
  exit 0
fi
compose exec -T forgepilot cat "/var/lib/forgepilot/demo.json.v$schema.bak" | cmp - "${backup[0]}"

# Both the deployment guard and the actual old binary must reject schema 9.
container=$(compose ps -q forgepilot)
if deploy rollback >"$tmp/rollback.log" 2>&1; then exit 1; fi
grep -Fq 'Schema mismatch.' "$tmp/rollback.log"
[[ $(compose ps -q forgepilot) == "$container" && $(image_id) == "$current" ]]
exercise upgraded
old_check <"${backup[0]}"
compose exec -T forgepilot cat /var/lib/forgepilot/demo.json >"$tmp/upgraded.json"
# Test the exit code, not version-dependent log text. Exclude Docker launch
# failures, and use the same image and mode that just accepted its own data.
if old_check <"$tmp/upgraded.json" >/dev/null 2>&1; then
  echo 'Old service accepted a newer state schema' >&2
  exit 1
else
  [[ $? == 1 ]]
fi

# A deliberate offline restore makes the old image usable again. Repeated
# migration needs a fresh .bak without losing the first pre-upgrade bytes.
deploy down
# Recovery still works if the candidate image is unavailable.
isolated docker image rm "$image" >/dev/null
deploy restore "${backup[0]}"
deploy rollback
[[ $(image_id) == "$previous" ]]
if (( schema >= 5 )); then check_restored_registry; fi
exercise restored
compose exec -T forgepilot sh -ec 'cat /var/lib/forgepilot/demo.json.before-restore-*.v"$1".bak' \
  check "$schema" | cmp - "${backup[0]}"
deploy up
exercise remigrated
compose exec -T forgepilot cat "/var/lib/forgepilot/demo.json.v$schema.bak" | old_check
if (( schema >= 6 )); then
  # A schema-6/7/8 backup is wrapped in schema 9 before first startup. The old
  # binary must reject the resulting bytes even with its normal checker.
  isolated python3 -I -B - "$schema" >"$tmp/live-review.json" <<'PY'
import json, runpy, sys
ops = runpy.run_path("scripts/maintenance.py")
raw = json.dumps(dict(mode="live", schema_version=int(sys.argv[1]), tasks=[], paused=False)).encode()
sys.stdout.buffer.write(ops["restore_bytes"](ops["snapshot"](raw, "live"), raw))
PY
  check_live() {
    isolated docker run --rm -i --network=none --read-only --pull=never --log-driver=none \
      --cap-drop=ALL --security-opt=no-new-privileges "$1" "$2" live <"$tmp/live-review.json"
  }
  check_live "$(image_id)" -check-restore-review
  for flag in -check-state -check-restore-review; do
    if check_live "$rollback" "$flag" >/dev/null 2>&1; then
      echo "Legacy controller accepted a protected restore with $flag" >&2
      exit 1
    else
      [[ $? == 1 ]]
    fi
  done
  if (( schema >= 7 )); then
    # Use the pinned release to exercise its original restore envelope
    # whose original data has not yet been migrated on first startup.
    isolated python3 -I -B - >"$tmp/live-review.json" <<'PY'
import runpy, sys
ops = runpy.run_path("../old/scripts/maintenance.py")
raw = b'{"mode":"live","schema_version":6,"tasks":[],"paused":false}'
sys.stdout.buffer.write(ops["restore_bytes"](ops["snapshot"](raw, "live"), raw))
PY
    check_live "$rollback" -check-restore-review
    check_live "$(image_id)" -check-restore-review
  fi
fi
if [[ $release == 1.17.0 || $release == 1.18.0 || $release == 1.19.0 || $release == 1.20.0 ]]; then
  # Offline only. Exercise the actual restore helper and volume lock against
  # pinned images and a synthetic upgrade checkpoint. Never start live mode.
  isolated docker image tag "$(image_id)" "$saved"
  deploy down
  git -C "$repo" archive HEAD -- compose.live.yaml | tar -xf - -C "$tmp/new"
  isolated docker build --target runner --label "forgepilot.upgrade.test=$project" -t "$runner" "$tmp/old"
  runner_id=$(isolated docker image inspect -f '{{.Id}}' "$runner")
  [[ $runner_id =~ ^sha256:[0-9a-f]{64}$ ]]
  tag="forgepilot-rollback:${runner_id#sha256:}"
  if isolated docker image inspect "$tag" >/dev/null 2>&1; then exit 1; fi
  runner_rollback=$tag
  isolated docker image tag "$runner_id" "$runner_rollback"
  cat >config.json <<'JSON'
{
  "mode":"live","scan_minutes":0,"scanners":[],
  "model_endpoint":"https://model.invalid/v1","model":"offline",
  "input_per_million_usd":1,"output_per_million_usd":2,
  "repositories":[{"name":"sample/offline","base":"main","paths":["src/"],
                   "test_image":"alpine:3.22","test_command":["sh","check.sh"]}]
}
JSON
  isolated python3 -I -B - "$previous" "$runner_id" "$schema" <<'PY'
import json, os, runpy, sys
from pathlib import Path
fixtures = runpy.run_path("scripts/test-maintenance.py")
ops = fixtures["ops"]
version = int(sys.argv[3])
raw = json.dumps(dict(fixtures["live_upgrade_snapshot"](manual_repair=False), schema_version=version)).encode()
path = ops.backup(raw, "live")
project = os.environ["COMPOSE_PROJECT_NAME"]
controller, runner = sys.argv[1:3]
release = {"schema": version, "images": {"forgepilot": controller, "runner": runner},
           "backup": str(path), "secrets": False, "controller_sha256": ops.controller_hash(controller),
           "config_sha256": ops.digest(Path("config.json").read_bytes()), "backup_sha256": ops.digest(raw)}
ops.write_private(ops.BACKUPS / f"rollback-{project}-live.json", json.dumps(release).encode())
PY
  live=(backups/live-*.json)
  [[ ${#live[@]} == 1 && -s ${live[0]} ]]
  live_restore() { isolated FORGEPILOT_DOCKER_GID=0 sh scripts/deploy.sh live restore "$@"; }
  read_mount() {
    isolated docker run --rm --network=none --read-only --pull=never --log-driver=none --no-healthcheck \
      --cap-drop=ALL --security-opt=no-new-privileges --user=10001:10001 --entrypoint=/bin/sh \
      --mount "type=volume,src=${project}_data,dst=/data,readonly" "$rollback" -ec "$1"
  }
  # Even for a matching backup an old installed controller must fail closed
  # before the restore creates a lock or writes any live data.
  isolated docker image tag "$previous" "$image"
  if live_restore "${live[0]}" >"$tmp/reject.log" 2>&1; then exit 1; fi
  grep -Fq 'Live restore review check failed.' "$tmp/reject.log"
  read_mount 'test ! -e /data/live.json && test ! -e /data/live.lock'
  isolated docker image tag "$saved" "$image"
  live_restore "${live[0]}"
  read_mount 'cat /data/live.json' >"$tmp/guarded.json"
  live_restore "${live[0]}" --legacy-restore
  read_mount 'cat /data/live.json' >"$tmp/legacy.json"
  if (( schema >= 7 )); then
    cp "$tmp/legacy.json" "$tmp/live-review.json"
    check_live "$rollback" -check-restore-review
    check_live "$saved" -check-restore-review
  fi
  isolated python3 -I -B - "${live[0]}" "$tmp/guarded.json" "$tmp/legacy.json" <<'PY'
import runpy, sys
from pathlib import Path
ops = runpy.run_path("scripts/test-maintenance.py")["ops"]
source, guarded, legacy = (Path(name).read_bytes() for name in sys.argv[1:])
before = ops.snapshot(source, "live")
current = ops.snapshot(guarded, "live")
older = ops.snapshot(legacy, "live")
review = current.pop("restore_review")
assert review["source_sha256"] == ops.digest(source)
assert current["schema_version"] == 9 and current["restore_source_schema"] == before["schema_version"]
current["schema_version"] = current.pop("restore_source_schema")
if before["schema_version"] >= 7:
    previous = older.pop("restore_review")
    assert previous["source_sha256"] == review["source_sha256"] and previous["id"] != review["id"]
    assert older["schema_version"] == older.pop("restore_source_schema") == before["schema_version"]
assert current == older and "restore_review" not in older and older["paused"]
assert older["tasks"] == before["tasks"] and older["history"] == before["history"]
assert older["access"] == {"tokens": [], "audit": before["access"]["audit"]}
assert set(older["inbox"]) == {"root"}
print("Offline live restore blocked the old controller and distinguished protected and legacy restores")
PY
fi
echo "ForgePilot $release upgrade, rollback guards and repeat migration passed."
