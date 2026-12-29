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
  *) echo 'Expected a pinned ForgePilot 1.5.0, 1.8.0, 1.11.0, 1.12.0, 1.14.0 or 1.15.0 checkout' >&2; exit 1 ;;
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

key, actor_id, task_id = json.loads(proof.read_text())
if schema == 5:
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
    if release == "1.15.0" and phase == "seed":
        # Preserve both the active policy and the earlier revision.
        for limit in (3, 2):
            row = {"repo": "demo/checkout", "require_approval": True, "manual_ci": True, "max_files": limit}
            api("settings", {"revision": api("settings")["revision"], "values": {"repo_policies": [row]}})
    policies = api("settings")["config"].get("repo_policies")
    if release == "1.15.0":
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
assert state["schema_version"] == (schema if phase in ("seed", "restored") else 6)
assert state["mode"] == "demo" and state["paused"] and not state["storage_fault"]
assert "publication_proofs" not in state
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
if sys.argv[2] == "1.15.0":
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
compose exec -T forgepilot cat "/var/lib/forgepilot/demo.json.v$schema.bak" | cmp - "${backup[0]}"

# Both the deployment guard and the actual old binary must reject schema 6.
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
if [[ $schema == 5 ]]; then check_restored_registry; fi
exercise restored
compose exec -T forgepilot sh -ec 'cat /var/lib/forgepilot/demo.json.before-restore-*.v"$1".bak' \
  check "$schema" | cmp - "${backup[0]}"
deploy up
exercise remigrated
compose exec -T forgepilot cat "/var/lib/forgepilot/demo.json.v$schema.bak" | old_check
echo "ForgePilot $release upgrade, rollback guards and repeat migration passed."
