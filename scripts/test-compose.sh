#!/usr/bin/env bash
# Run only on a disposable Linux Docker host. Uses a fresh, uniquely named
# project and never reads .env, a real configuration or real credentials.
set -euo pipefail
cd "$(dirname "$0")/.."
sh -n scripts/deploy.sh
project="forgepilot-smoke-$$-$RANDOM"
scratch="$(mktemp -d)"
touch "$scratch/empty.env"
dc=(docker compose --env-file "$scratch/empty.env" --project-name "$project" -f compose.yaml)
cleanup() {
  result=$?
  if (( result != 0 )); then
    # A regression can expose request contents. Never publish unchecked logs.
    "${dc[@]}" ps --all >&2 || true
  fi
  "${dc[@]}" down --volumes --remove-orphans --rmi local || result=1
  rm -f -- "$scratch/live.json" "$scratch/empty.env" "$scratch/before" "$scratch/after" "$scratch/selection" "$scratch/runner-requests" "$scratch/secrets/dashboard" "$scratch/secrets/provider-critic"
  if [[ -d "$scratch/secrets" ]]; then rmdir "$scratch/secrets"; fi
  rmdir "$scratch"
  exit "$result"
}
trap cleanup EXIT
unset FORGEPILOT_TOKEN_FILE FORGEPILOT_PRIVATE_KEY_FILE FORGEPILOT_APP_ID \
  FORGEPILOT_INSTALLATION_ID FORGEPILOT_MODEL_KEY_FILE FORGEPILOT_GITHUB_TOKEN_FILE \
  FORGEPILOT_WEBHOOK_SECRET FORGEPILOT_WEBHOOK_SECRET_FILE
export FORGEPILOT_TOKEN="disposable-dashboard-$project"
export FORGEPILOT_PORT=18081
export FORGEPILOT_LOG_FORMAT=json FORGEPILOT_LOG_LEVEL=info
export FORGEPILOT_API_CPUS=0.75 FORGEPILOT_API_MEMORY=768m FORGEPILOT_API_PIDS=160
export FORGEPILOT_RUNNER_CPUS=0.5 FORGEPILOT_RUNNER_MEMORY=384m FORGEPILOT_RUNNER_PIDS=128

# Check the runtime rather than relying on the declared image defaults.
check_service() {
  local cid
  cid="$("${dc[@]}" ps -q "$1")"
  [[ "$(docker inspect -f '{{.HostConfig.ReadonlyRootfs}}' "$cid")" == true ]]
  if [[ "$1" == forgepilot ]]; then
    [[ "$(docker inspect -f '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}} {{.HostConfig.PidsLimit}}' "$cid")" == "750000000 805306368 160" ]]
  else
    [[ "$(docker inspect -f '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}} {{.HostConfig.PidsLimit}}' "$cid")" == "500000000 402653184 128" ]]
  fi
  [[ "$(docker inspect -f '{{.HostConfig.LogConfig.Type}} {{index .HostConfig.LogConfig.Config "max-size"}} {{index .HostConfig.LogConfig.Config "max-file"}}' "$cid")" == "json-file 10m 3" ]]
  "${dc[@]}" exec -T "$1" sh -ec 'test "$(id -u)" -ne 0'
}
check_dashboard() {
  check_service forgepilot
  "${dc[@]}" exec -T forgepilot sh -ec '
    test ! -e /var/run/docker.sock
    command -v flock >/dev/null
    if command -v docker; then exit 1; fi
  '
  python3 -I - "$@" "$scratch/selection" <<'PY'
import http.client
import json
import os
import re
import secrets
import sys
import time

def request(path, *, auth=False, post=None, expected=200):
    conn = http.client.HTTPConnection("127.0.0.1", int(os.environ["FORGEPILOT_PORT"]), timeout=10)
    headers = {"Content-Type": "application/json"}
    if auth:
        headers["Authorization"] = "Bearer " + os.environ["FORGEPILOT_TOKEN"]
    payload = json.dumps(post).encode() if post is not None else None
    conn.request("POST" if payload else "GET", path, payload, headers)
    response = conn.getresponse()
    body = response.read()
    conn.close()
    assert response.status == expected, (path, response.status)
    return json.loads(body)

for path in ("/healthz", "/readyz"):
    assert request(path)["status"] == "ok", path
request("/api/state", expected=401)
request("/api/v1/state?view=report", expected=401)
request("/api/v1/state?view=usage", expected=401)
request("/api/tokens/history", expected=401)
request("/api/v1/schedules", expected=401)
request("/api/settings", expected=401)
request("/api/v1/providers", expected=401)
request("/api/v1/runner", expected=401)
request("/api/config/validate", post={}, expected=401)
mode = sys.argv[1]
report = request("/api/v1/state?view=report", auth=True)
assert report["view"] == "report" and report["mode"] == mode and isinstance(report["tasks"], list)
assert ("planning_calls" in report) == (mode == "live")
compact = request("/api/v1/state?view=usage", auth=True)
assert compact["view"] == "usage" and compact["mode"] == mode
assert ("planning_calls" in compact) == (mode == "live")
assert isinstance(compact["labels"], list)
assert [t["id"] for t in compact["tasks"]] == [t["id"] for t in report["tasks"]]
assert all(isinstance(t["agent_calls"], list) for t in compact["tasks"])
long_term = request("/api/v1/tokens/history", auth=True)
assert long_term["view"] == "token_history" and long_term["mode"] == mode
assert long_term["planning"] == (mode == "live") and isinstance(long_term["rows"], list)
assert not long_term["rows"] or mode == "live"
for asset in ("token-data.js", "token-history.js", "tokens.js", "tokens.css", "providers.js", "providers.css"):
    conn = http.client.HTTPConnection("127.0.0.1", int(os.environ["FORGEPILOT_PORT"]), timeout=10)
    conn.request("GET", "/" + asset)
    response = conn.getresponse()
    assert response.status == 200 and b"<!doctype" not in response.read().lower(), asset
    conn.close()
settings = request("/api/settings", auth=True)
assert settings["runtime"]["auth"] and settings["config"]["mode"] == mode
center = request("/api/v1/providers", auth=True)
assert center["mode"] == mode
for usage in [center["unassigned"], *(p["usage"] for p in center["providers"])]:
    assert usage["cache_reported_calls"] == usage["usage_calls"] == 0
runner = request("/api/v1/runner", auth=True)
assert runner["mode"] == mode and runner["ready"] and "reason" not in runner
if mode == "demo":
    assert runner["kind"] == runner["status"] == "demo" and runner["checks"] == 0
    assert runner["slots"] == runner["required_images"] == 0 and "checked_at" not in runner
    assert center["providers"] == [] and center["message"]
    request("/api/providers/check", auth=True, post={"provider": "default"}, expected=409)
else:
    # Only read local data. The live stack uses unreachable .invalid domains.
    assert runner["kind"] == "sidecar" and runner["status"] == "ready"
    assert runner["checks"] > 0 and runner["consecutive_failures"] == 0
    assert runner["required_images"] == runner["slots"] == 1
    assert (runner["cpu"], runner["memory_mib"], runner["pids"]) == (1.5, 768, 96)
    assert all(value not in json.dumps(runner) for value in ["sample/offline", "alpine:", "runner.sock"])
    if "recovered" in sys.argv:
        assert 0 < runner["failed_checks"] < runner["checks"]
    primary, critic = center["providers"]
    assert (primary["id"], primary["host"]) == ("default", "model.invalid")
    assert (critic["id"], critic["host"]) == ("critic", "critic.invalid")
    for item in (primary, critic):
        assert not item["anonymous"] and item["keys"]["total"] == item["keys"]["preferred"] == 1
        assert not item["checking"] and "last_check" not in item and item["usage"]["calls"] == 0
        assert "model_usage" not in item
    assert any(b["stage"] == "review" and b["model"] == "other" for b in critic["bindings"])
    assert "sample/offline" not in json.dumps(center)
for key in ("FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN", "FORGEPILOT_MODEL_KEY","TEST_CRITIC_KEY"):
    if os.environ.get(key):
        assert os.environ[key] not in json.dumps(settings), "settings exposed credentials"
        assert os.environ[key] not in json.dumps(center), "provider summary exposed credentials"
        assert os.environ[key] not in json.dumps(runner), "runner summary exposed credentials"
        assert os.environ[key] not in json.dumps(report), "report exposed credentials"
        assert os.environ[key] not in json.dumps(compact), "usage exposed credentials"

# Validate an export in both modes without deploying it or contacting a provider.
draft = {
    "mode": "live", "require_approval": True, "model": "no-call",
    "model_endpoint": "https://model.invalid/v1",
    "input_per_million_usd": 1, "output_per_million_usd": 2,
    "repositories": [{"name": "sample/draft", "base": "main", "paths": ["src/"],
                      "test_image": "alpine:3.22", "test_command": ["sh", "check.sh"]}],
}
assert request("/api/config/validate", auth=True, post=draft)["message"]
retry_profile = {"rate_limit_retries": 2, "retry_delay_seconds": 60}
assert request("/api/config/validate", auth=True, post={**draft, "agents": {"main": retry_profile}})["message"]
request("/api/config/validate", auth=True, post={**draft, "agents": {"main": {"rate_limit_retries": None}}}, expected=400)
request("/api/config/validate", auth=True, post={**draft, "agents": {"planner": {"retry_delay_seconds": 1}}}, expected=409)
assert request("/api/config/validate", auth=True, post={**draft, "workflow": {"goal_context_files": 8}})["message"]
for invalid in (None, False, 1.5, 9):
    request("/api/config/validate", auth=True, post={**draft, "workflow": {"goal_context_files": invalid}}, expected=400)
request("/api/config/validate", auth=True, post={**draft, "workers": 0}, expected=409)
if mode == "live":
    for name in ("FORGEPILOT_MODEL_KEY", "TEST_CRITIC_KEY"):
        collision = {**draft, "model": "mistake-" + os.environ[name]}
        refusal = request("/api/config/validate", auth=True, post=collision, expected=409)
        assert os.environ[name] not in json.dumps(refusal)
assert request("/api/settings", auth=True)["revision"] == settings["revision"]

overrides = {"workers": 3, "daily_tasks": 17,
             "agents": {"main": {"model": "writer", "temperature": 0, **retry_profile},
                        "planner": {"enabled": True, "model": "advisor", "rate_limit_retries": 1},
                        "reviewer": {"model": "critic"}, "repair": {"enabled": False},
                        "specialists": [{"name": "Audit", "stage": "review", "enabled": False,
                                         "advice_from": [], **retry_profile}]},
             "workflow": {"branch_group":"ci","scan_limit":3,"pause_review_failure":True,"goal_context_files":8}}
if mode == "demo" and "scan" in sys.argv:
    patch = {"revision": settings["revision"], "values": overrides}
    assert request("/api/settings", auth=True, post=patch)["message"]
    settings = request("/api/settings", auth=True)
    assert settings["revision"] != patch["revision"]
state = request("/api/state", auth=True)
assert state["mode"] == mode and not state["storage_fault"]
assert state["schema_version"] == 10 and "inflight_calls" not in state and "publication_proofs" not in state
assert "pr_bindings" not in state and "review_candidates" not in state
assert not state.get("restore_required") and "restore_review" not in state
if mode == "live":
    assert not state["tasks"], "demo tasks leaked into live state"
    assert not settings["overrides"] and not settings["changes"], "demo settings leaked into live"
    assert settings["config"] == settings["defaults"]
    assert settings["config"]["agents"]["reviewer"]["provider"] == "critic"
    assert settings["config"]["sandbox"]["slots"] == 1
    quote = request("/api/v1/workflows/preview", auth=True, post={
        "repo": "sample/offline", "revision": settings["revision"], "source": "manual",
        "complexity": "simple", "values": {"model_routes": [
            {"complexity": "simple", "main": {"model": "tiny"}, "max_attempt_usd": 0.0001},
            {"complexity": "complex", "main": {"model": "complex-work"}}]}})
    assert quote["first"]["blocked"] and quote["first"]["matched_route"] == 1
    assert quote["first"]["route"] == 0 and quote["first"]["attempt_usd"] > 0.0001
    assert quote["repair"]["route"] == 2 and quote["repair"]["complexity"] == "complex"
    roles = request("/api/v1/agents/prompts/preview", auth=True, post={
        "revision": settings["revision"], "values": {
            "prompt_templates": [{"id": "shared", "name": "Common rules", "body": "Keep {{task}} literal."}],
            "agents": {**settings["config"]["agents"], "main": {"prompt_template": "shared", "prompt": "Review."}}}})
    assert roles["roles"][0]["prompt"] == "Keep {{task}} literal.\n\nReview."
    assert roles["roles"][0]["bytes"] == len(roles["roles"][0]["prompt"].encode())
    policy = {"repo": "sample/offline", "max_files": 1, "max_lines": 2000, "require_approval": True,
              "test_timeout_seconds": 23, "manual_conflict": True, "review_prompt_template": "rules"}
    values = {"repo_policies": [policy], "prompt_templates": [
        {"id": "rules", "name": "Project", "body": "Follow this repository's conventions."}]}
    trial = {"repo": policy["repo"], "revision": settings["revision"], "values": values}
    roles = request("/api/v1/agents/prompts/preview", auth=True, post=trial)
    assert roles["roles"][1]["repo_prompt_template"] == "rules"
    assert roles["roles"][1]["prompt"] == values["prompt_templates"][0]["body"]
    result = request("/api/v1/workflows/preview", auth=True, post={**trial, "source":"manual"})
    assert result["policy"]["manual_conflict"] and result["policy"]["max_files"] == 1
    assert result["policy"]["max_lines"] == settings["config"]["max_lines"]
    assert result["require_approval"] and result["test"]["timeout_seconds"] == 23
    assert "Follow this repository" not in json.dumps(result["agents"])
    request("/api/settings", auth=True, post={
        "revision": settings["revision"], "values":{"repo_policies":[{**policy, "repo":"unknown/path"}]}}, expected=409)
    assert request("/api/settings", auth=True)["revision"] == settings["revision"]
else:
    assert set(settings["overrides"]) == set(overrides) and len(settings["changes"]) == 1
    assert all(settings["config"][k] == v for k, v in overrides.items())
    preview = request("/api/v1/workflows/preview", auth=True, post={
        "repo": "demo/checkout", "revision": settings["revision"], "source": "manual", "values": {}})
    roles = {r["model"]: (r["rate_limit_retries"], r["retry_delay_seconds"])
             for wave in preview["first"]["waves"] for r in wave["roles"]}
    assert roles == {"writer": (2, 60), "advisor": (1, 2), "critic": (0, 0)}
    audit_role, = preview["agents"]["specialists"]
    assert audit_role["advice_from"] == []
    team = dict(preview["agents"], specialists=[dict(audit_role, enabled=True, model="audit")])
    result = request("/api/v1/workflows/preview", auth=True, post={
        "repo": "demo/checkout", "revision": settings["revision"], "source": "manual", "values": {"agents": team}})
    for phase in ("first", "repair"):
        inputs = {r["model"]: r["advice_from"] for w in result[phase]["waves"] for r in w["roles"]}
        assert inputs == {"advisor": [], "writer": ["规划"], "critic": ["规划"], "audit": []}
    assert state["workers"] == overrides["workers"] and state["daily_limit"] == overrides["daily_tasks"]
    if "scan" in sys.argv:
        assert not state["tasks"]
        scope = {"repo": "demo/checkout", "source": "duplicate"}
        request("/api/scan/preview", post=scope, expected=401)
        audit = request("/api/access", auth=True)["audit"]
        check = request("/api/v1/scan/preview", auth=True, post=scope)
        assert check["mode"] == "demo" and check["repo"] == scope["repo"]
        assert check["source"] == scope["source"] and check["scan_limit"] == 3
        assert check["remaining"] == state["daily_limit"] - state["today_tasks"]
        assert not check["truncated"] and (check["eligible"], check["duplicates"], check["limited"]) == (1, 0, 0)
        item, = check["items"]
        assert item["source"] == scope["source"] and item["status"] == "eligible" and item["title"]
        assert item["selectable"] is True and re.fullmatch("[0-9a-f]{64}", check["preview_id"])
        event, *older = request("/api/access", auth=True)["audit"]
        assert older == audit and event["actor_id"] == "root" and event["action"] == "scan.preview"
        after = request("/api/state", auth=True)
        for field in ("tasks", "today_tasks", "today_prs", "spent_usd", "reserved_usd", "last_scan", "repo_limits"):
            assert after[field] == state[field], field
        assert request("/api/settings", auth=True)["revision"] == settings["revision"]
        # The filtered preview has one row. Commit just that candidate,
        # then let the existing full scan discover the other two samples.
        key = secrets.token_hex(16)
        choice = dict(scope, preview_id=check["preview_id"], indices=[1], idempotency_key=key)
        created = request("/api/v1/scan/selected", auth=True, post=choice)
        assert created["created"] == 1 and created["replayed"] is False
        uid, = created["task_ids"]
        assert re.fullmatch("[0-9a-f]{16}", uid) and re.fullmatch("[0-9a-f]{24}", created["batch_id"])
        selected = request("/api/state", auth=True)
        assert "scan_receipts" not in selected and selected["today_tasks"] == state["today_tasks"] + 1
        chosen, = selected["tasks"]
        assert chosen["id"] == uid and chosen["source"] == scope["source"]
        # Never persist a token, candidate title or task content in this handoff.
        with open(sys.argv[-1], "x", encoding="ascii") as out:
            json.dump([check["preview_id"], key, created["batch_id"], uid], out)
        request("/api/scan", auth=True, post={})
    else:
        assert len(state["tasks"] or []) == 3, "task state lost on recreation"
    deadline = time.monotonic() + 60
    while True:
        tasks = request("/api/state", auth=True)["tasks"] or []
        if len(tasks) == 3 and all(t["status"] == "pr_open" for t in tasks):
            break
        assert not any(t["status"] == "failed" for t in tasks), "demo task failed"
        assert time.monotonic() < deadline, "timed out waiting for the three demo tasks"
        time.sleep(1)
    assert {t["source"] for t in tasks} == {"todo", "duplicate", "missing_test"}
    repeated = request("/api/scan/preview", auth=True, post={"repo":"demo/checkout","source":"duplicate"})
    assert repeated["eligible"] == 0 and repeated["duplicates"] == 1
    assert repeated["items"][0]["status"] == "duplicate" and repeated["items"][0]["selectable"] is False
    assert all(t["diff"] and not t["pr_url"] for t in tasks)
    assert all(t["branch"].startswith("forgepilot/ci/") for t in tasks)
    for t in tasks:
        assert [c["model"] for c in t["agent_calls"]] == ["advisor", "writer", "critic"]
        assert all(c["status"] == "simulated" and c["cost_usd"] == 0 for c in t["agent_calls"])
        assert all("rate_limit_retries" not in c for c in t["agent_calls"])
        assert all("goal_context_files" not in c for c in t["agent_calls"])
    print(*sorted(t["id"] for t in tasks))
PY
}

echo 'Starting demo and waiting for draft previews'
"${dc[@]}" build
preflight=(run --rm --no-deps -T)
control=(forgepilot -doctor -listen :8080)
if diagnostic=$(FORGEPILOT_TOKEN='' "${dc[@]}" "${preflight[@]}" "${control[@]}" 2>&1); then
  echo 'Accepted missing administrator token' >&2
  exit 1
fi
[[ $diagnostic == *'Control preflight: '* && $diagnostic == *FORGEPILOT_TOKEN* ]]
"${dc[@]}" "${preflight[@]}" "${control[@]}"
"${dc[@]}" up -d --no-build --wait --wait-timeout 120
check_dashboard demo scan > "$scratch/before"
previous="$("${dc[@]}" ps -q forgepilot)"
echo 'Verifying user accounts, ephemeral sessions and offline restore'
python3 -I -B - "$scratch/selection" "${dc[@]}" <<'PY'
import http.client
import json
import os
import re
import secrets
import subprocess
import sys
import tempfile
from pathlib import Path

preview_id, selection_key, batch_id, selected_id = json.loads(Path(sys.argv[1]).read_bytes())
choice = {"repo": "demo/checkout", "source": "duplicate", "indices": [1],
          "preview_id": preview_id, "idempotency_key": selection_key}
dc = sys.argv[2:]
root = os.environ["FORGEPILOT_TOKEN"]
port = int(os.environ["FORGEPILOT_PORT"])
private = [root, preview_id, selection_key]

def api(path, data=None, token=root, status=200):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=20)
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    conn.request("GET" if data is None else "POST", "/api/" + path,
                 None if data is None else json.dumps(data), headers)
    response = conn.getresponse()
    raw = response.read()
    conn.close()
    assert response.status == status, (path, response.status)
    assert not any(value.encode() in raw for value in private), "credentials in response"
    if status == 200:
        return json.loads(raw)

def compose(*args):
    result = subprocess.run([*dc, *args], capture_output=True, timeout=150)
    assert result.returncode == 0, ("Compose operation failed", args[0])
    return result.stdout

def maintenance(action, source=""):
    # Operate on the existing disposable project from a private backup
    # directory. Explicit absolute Compose paths keep .env out of this test.
    options = dc[2:]
    options[options.index("-f")+1] = str(Path("compose.yaml").resolve())
    options[options.index("--env-file")+1] = str(Path(options[options.index("--env-file")+1]).resolve())
    result = subprocess.run([sys.executable, "-I", "-B", str(Path("scripts/maintenance.py").resolve()),
                             "demo", action, str(source), *options], cwd=directory, capture_output=True, timeout=180)
    assert result.returncode == 0, ("Maintenance operation failed", action)
    assert not any(v.encode() in result.stdout + result.stderr for v in private), "credential in maintenance logs"

def assert_private_logs():
    logs = compose("logs", "--no-color", "forgepilot")
    assert not any(value.encode() in logs for value in private), "credentials in control logs"

def replay_selection():
    before = api("state")
    assert len(before["tasks"]) == 3 and "scan_receipts" not in before
    replay = api("scan/selected", choice)
    assert replay["replayed"] is True and replay["created"] == 1
    assert replay["task_ids"] == [selected_id] and replay["batch_id"] == batch_id
    after = api("state")
    for field in ("tasks", "today_tasks", "today_prs", "spent_usd", "last_scan"):
        assert before[field] == after[field], field
    event, = [e for e in api("access")["audit"] if e["action"] == "scan.selected"]
    assert event["actor_id"] == "root" and event["target_id"] == batch_id

def invite(username):
    response = api("users", {"username": username, "name": "Compose " + username,
                             "role": "viewer", "repositories": ["demo/checkout"]})
    assert response["user"]["status"] == "invited" and response["invite_code"]
    private.append(response["invite_code"])
    return response["user"]["id"], response["invite_code"], response["user"]["revision"]

def login():
    result = api("auth/login", credentials, None)
    session = result["session"]
    assert session and result["expires_at"]
    private.append(session)
    actor = api("access/me", token=session)
    assert actor["id"] == user and actor["username"] == "observer" and actor["session"]
    assert actor["role"] == "viewer" and actor["scope"] == "selected" and actor["repositories"] == ["demo/checkout"]
    api("users", token=session, status=403)
    return session

user, code, first_revision = invite("observer")
pending, unused, pending_revision = invite("pending")
password = secrets.token_urlsafe(32)
private.append(password)
credentials = {"username": "observer", "password": password}
activation = {"invite_code": code, "password": password}
api("auth/activate", activation, None)
api("auth/activate", activation, None, 401)
session = login()
api("v1/scan/preview", {"repo": "demo/checkout", "source": "duplicate"}, session, 403)
api("v1/scan/selected", choice, session, 403)
api("inbox", {"action": "mute", "kind": "budget"}, session)
api("inbox", {"action": "mute", "kind": "merged"})
delegated = api("access/tokens", {"name": "Compose", "role": "viewer", "days": 1})["token"]
private.append(delegated)
# Keep the plan disabled. The persistence checks must not depend on the
# current minute or enqueue additional tasks during the existing smoke test.
plan = {"action":"create", "repo":"demo/checkout", "source":"todo",
        "cron":"13 4 * * 1", "enabled":False, "max_new_tasks":10000}
api("v1/schedules", token=delegated, status=403)
api("schedules", plan, session, 403)
plan_id = api("v1/schedules", plan)["id"]

def check_limit(value):
    board = api("v1/schedules")
    row, = board["schedules"]
    assert board["scan_limit"] == 3 and row["id"] == plan_id and row["available"] and not row["enabled"]
    assert row.get("max_new_tasks", 0) == value and row["effective_limit"] == min(value or 3, 3)
    assert row["last_added"] == 0 and "last_minute" not in row
    assert re.fullmatch("[0-9a-f]{64}", row["revision"])
    return row["revision"]

change = {"action":"limit", "id":plan_id, "max_new_tasks":0, "revision":check_limit(10000), "confirm_live":True}
assert api("schedules", change)["id"] == plan_id
api("v1/schedules", dict(change, max_new_tasks=1), status=409)
assert api("v1/schedules", dict(change, max_new_tasks=1, revision=check_limit(0)))["id"] == plan_id
check_limit(1)
assert_private_logs()
before = compose("ps", "-q", "forgepilot")
compose("up", "-d", "--force-recreate", "--wait", "--wait-timeout", "120")
assert compose("ps", "-q", "forgepilot") != before
replay_selection()
check_limit(1)
api("access/me", token=session, status=401)
api("access/me", token=delegated)
session = login()
assert api("inbox", token=session)["muted"] == ["budget"]
users = api("users")
assert users["managed"] and {u["status"] for u in users["users"]} == {"active", "invited"}
assert all(k not in json.dumps(users) for k in ("password_digest", "invite_digest", "salt", "invite_code"))

with tempfile.TemporaryDirectory() as directory:
    maintenance("backup")
    backup, = Path(directory, "backups").glob("demo-*.json")
    assert backup.stat().st_mode & 0o777 == 0o600
    maintenance("verify", backup)
    source = backup.read_bytes()
    assert not any(v.encode() in source for v in private), "plaintext credentials in backup"
    snapshot = json.loads(source)
    assert snapshot["schema_version"] == 10 and user in snapshot["inbox"]
    receipt, = snapshot["scan_receipts"]
    assert receipt["batch_id"] == batch_id and receipt["task_ids"] == [selected_id]
    schedule, = snapshot["schedules"]
    assert schedule["id"] == plan_id and schedule["max_new_tasks"] == 1
    assert "revision" not in schedule and "effective_limit" not in schedule
    agents = snapshot["settings"]["values"]["agents"]
    assert agents["main"]["rate_limit_retries"] == 2 and agents["specialists"][0]["retry_delay_seconds"] == 60
    assert agents["specialists"][0]["advice_from"] == []
    assert snapshot["settings"]["values"]["workflow"]["goal_context_files"] == 8
    registry = snapshot["access"]
    saved = {u["id"]: u for u in registry["users"]}
    private.extend([saved[user]["salt"], saved[user]["password_digest"], saved[pending]["invite_digest"]])
    assert all(private)
    revisions = {u["id"]: u["revision"] for u in api("users")["users"]}
    assert revisions[user] != first_revision and revisions[pending] == pending_revision
    api("state")
    api("users/" + user + "/disable", {"revision": first_revision}, status=409)
    api("users/" + user + "/disable", {"revision": revisions[user]})
    api("users/" + pending + "/disable", {"revision": revisions[pending]})
    api("access/me", token=session, status=401)
    assert all(u["status"] == "disabled" for u in api("users")["users"])
    assert_private_logs()
    compose("down")
    maintenance("restore", backup)
    assert backup.read_bytes() == source
    compose("up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120")
    restored = json.loads(compose("exec", "-T", "forgepilot", "cat", "/var/lib/forgepilot/demo.json"))
    assert restored["paused"] and restored["schema_version"] == 10 and "restore_review" not in restored
    assert restored["schedules"] == snapshot["schedules"]
    assert restored["scan_receipts"] == snapshot["scan_receipts"]
    replay_selection()
    check_limit(1)
    assert restored["settings"]["values"]["agents"] == agents
    assert restored["settings"]["values"]["workflow"]["pause_review_failure"] is True
    assert restored["settings"]["values"]["workflow"]["goal_context_files"] == 8
    assert restored["access"]["audit"] == registry["audit"] and registry["audit"]
    assert not restored["access"].get("tokens") and not restored["access"].get("users")
    assert restored["inbox"] == {"root": snapshot["inbox"]["root"]}
    assert api("users")["users"] == []
    api("access/me", token=delegated, status=401)
    api("access/me", token=session, status=401)
    api("auth/login", credentials, None, 401)
    api("auth/activate", {"invite_code": unused, "password": password}, None, 401)
    assert_private_logs()
print("Verified account activation, restart, login, sanitized restore and audit retention")
PY
[[ "$previous" != "$("${dc[@]}" ps -q forgepilot)" ]]
check_dashboard demo > "$scratch/after"
[[ -s "$scratch/before" ]]
cmp "$scratch/before" "$scratch/after"

echo 'Validating billing, account and publication snapshots through the offline image checker'
python3 -I -B - "${dc[@]}" <<'PY'
import json
import runpy
import subprocess
import sys

fixtures = runpy.run_path("scripts/test-maintenance.py")

def check(data, expected, label, flag="-check-state"):
    result = subprocess.run([*sys.argv[1:], "exec", "-T", "forgepilot", "forgepilot", flag, data["mode"]],
                            input=json.dumps(data).encode(), capture_output=True, timeout=30)
    assert result.returncode == expected, (label, result.returncode)

state = fixtures["inflight_snapshot"]()
for version, expected in ((11, 1), (10, 0), (9, 0), (8, 0), (7, 0), (6, 0), (5, 0), (4, 0), (3, 1)):
    state["schema_version"] = version
    check(state, expected, ("in-flight fixture", version))
state["schema_version"] = 4
raw = json.dumps(state).encode()
for extra in (b'"schema_version":3', b'"INFLIGHT_CALLS":[]', b'"extra":{"id":0,"id":1}'):
    ambiguous = b"{" + extra + b"," + raw[1:]
    result = subprocess.run([*sys.argv[1:], "exec", "-T", "forgepilot", "forgepilot", "-check-state", "live"],
                            input=ambiguous, capture_output=True)
    assert result.returncode == 1, (extra, result.returncode)
print("Offline checker rejected ambiguous snapshots")
for version in (5, 6, 7, 8, 9, 10):
    check(dict(fixtures["account_snapshot"](), schema_version=version), 0, ("account fixture", version))
for index, data in enumerate(fixtures["invalid_account_snapshots"]()):
    check(data, 1, ("invalid account fixture", index))
print("Offline checker validated account fixtures")

for mode in ("demo", "live"):
    for legacy in (False, True):
        data = fixtures["goal_queue_audit_snapshot"](mode, legacy=legacy)
        check(data, 0, ("goal queue audit", mode, legacy))
        clean = json.loads(fixtures["ops"].restore_bytes(data, json.dumps(data).encode()))
        check(clean, 0, ("restored goal queue audit", mode, legacy),
              "-check-restore-review" if mode == "live" else "-check-state")
for index, data in enumerate(fixtures["invalid_goal_queue_audits"]()):
    check(data, 1, ("invalid goal queue audit", index))
print("Offline checker verified goal queue audit targets before and after restore")

schedule = fixtures["schedule_snapshot"]
for mode in ("demo", "live"):
    for version in (9, 10):
        check(schedule(mode, version), 0, ("inherited schedule limit", mode, version))
    for limit in (0, 1, 10000):
        check(schedule(mode, max_new_tasks=limit), 0, ("schedule limit", mode, limit))
for index, data in enumerate(fixtures["invalid_schedule_snapshots"]()):
    check(data, 1, ("invalid schedule limit", index))
for index, data in enumerate(fixtures["invalid_scan_limit_snapshots"]()):
    check(data, 1, ("invalid current or historical scan limit", index))
print("Offline checker validated schedule limits, old schemas and restore wrappers")

scan_flag = "-check-scan-receipts"
for mode in ("demo", "live"):
    selected = fixtures["scan_receipt_snapshot"](mode)
    check(selected, 0, ("scan selection", mode))
    check(selected, 0, ("scan receipt support", mode), scan_flag)
    del selected["scan_receipts"]
    check(selected, 0, ("older schema 10 snapshot", mode))
    check(selected, 1, ("missing scan receipts", mode), scan_flag)
for index, data in enumerate(fixtures["invalid_scan_receipt_snapshots"]()):
    check(data, 1, ("invalid scan selection", index), scan_flag)
print("Offline checker validated scan selection receipts and rejected missing or corrupt bindings")

claim_flag = "-check-attempt-settings"
dispatch = fixtures["attempt_settings_snapshot"]()
check(dispatch, 0, "dispatch settings reference")
check(dispatch, 0, "dispatch settings support", claim_flag)
dispatch["settings"]["version"] = 2
check(dispatch, 0, "historical dispatch settings", claim_flag)
del dispatch["history"]["abc"][0]["settings_at_claim"]
check(dispatch, 0, "older dispatch without a settings reference")
check(dispatch, 1, "missing dispatch settings", claim_flag)
for index, data in enumerate(fixtures["invalid_attempt_settings_snapshots"]()):
    check(data, 1, ("invalid dispatch settings", index))
print("Offline checker validated dispatch settings references and older history")

archive = fixtures["token_archive_snapshot"]()
check(archive, 0, "archived token totals")
check(archive, 0, "token archive support", "-check-token-archive")
bucket, = archive["token_archive"]["rows"]
bucket["cache_coverage"] = {"known": 1, "reported": 1}
check(archive, 0, "archived cache coverage")
check(archive, 0, "archived cache coverage support", "-check-token-archive")
bucket.update(calls=3, missing=1, cache_coverage={"known": 1, "reported": 0})
check(archive, 0, "unknown older cache split mixed with a receipt", "-check-token-archive")
del archive["token_archive"]
check(archive, 1, "missing token archive", "-check-token-archive")
for index, data in enumerate(fixtures["invalid_token_archives"]()):
    check(data, 1, ("invalid token archive", index))
print("Offline checker validated token archive compatibility")

decision_flag = "-check-review-decisions"
decision = fixtures["review_decision_snapshot"]()
check(decision, 0, "recorded review decision")
check(decision, 0, "review decision support", decision_flag)
del decision["tasks"][0]["agent_calls"][0]["review_rejected"]
check(decision, 0, "unmarked historical review")
check(decision, 1, "missing review decision", decision_flag)
for index, data in enumerate(fixtures["invalid_review_decision_snapshots"]()):
    check(data, 1, ("invalid review decision", index))
print("Offline checker validated review decisions and older unmarked calls")

retry_state = fixtures["retry_snapshot"]()
for stage in ("plan", "code", "review"):
    for status in ("ok", "failed"):
        retry_state["tasks"][0]["agent_calls"][0].update(stage=stage, status=status)
        check(retry_state, 0, ("task model retries", stage, status))
retry_state["goal_plans"] = [fixtures["retry_plan"]()]
for role in ("main", "reviewer", "repair", "planner", "specialists"):
    for history in (False, True):
        profile = {"rate_limit_retries": 2, "retry_delay_seconds": 0 if history else 60}
        retry_state["settings"] = fixtures["retry_settings"](role, profile, history)
        check(retry_state, 0, ("model retry settings", role, history))
for index, data in enumerate(fixtures["invalid_retry_snapshots"]()):
    check(data, 1, ("invalid model retry snapshot", index))
print("Offline checker validated model retry policies and counts")

for history in (False, True):
    for names, expected in (([], 0), (["分析", "规划"], 0), (["missing"], 1), (None, 1)):
        selection = fixtures["advice_settings"](names, history)
        data = dict(fixtures["retry_snapshot"](), schema_version=10, settings=selection)
        check(data, expected, ("specialist advice", history, names))
    misplaced = fixtures["retry_settings"]("planner", {"advice_from": []}, history)
    check(dict(data, settings=misplaced), 1, ("misplaced advice", history))
print("Offline checker validated current and historical advice sources")

context = fixtures["goal_context_snapshot"]()
context["goal_plans"] = [fixtures["context_plan"](0)]
for stage in ("plan", "code"):
    for fallback in (False, True):
        for count, status in ((0, "ok"), (8, "failed")):
            context["settings"] = fixtures["context_settings"](count, history=fallback)
            context["tasks"][1]["agent_calls"][0].update(stage=stage, status=status, fallback=fallback,
                                                        goal_context_files=count)
            check(context, 0, ("goal context", stage, count, fallback))
for index, data in enumerate(fixtures["invalid_goal_context_snapshots"]()):
    check(data, 1, ("invalid goal context", index))
for mode in ("demo", "live"):
    ordinary = dict(fixtures["retry_snapshot"](), mode=mode)
    call, = ordinary["tasks"][0]["agent_calls"]
    del call["rate_limit_retries"]
    call["goal_context_files"] = 0
    check(ordinary, 0, ("legacy ordinary task with zero context", mode))
print("Offline checker validated goal context settings and counts")

publication = fixtures["publication_snapshot"]
for stage in ("legacy", "ready", "ref", "create", "patch", "awaiting_approval"):
    check(publication(stage), 0, ("publication fixture", stage))
check(publication("ref", correction=True), 0, "existing PR reference")
legacy = dict(publication(), schema_version=5)
del legacy["publication_proofs"]
check(legacy, 0, "legacy pending publication")
for index, data in enumerate(fixtures["invalid_publication_snapshots"]()):
    check(data, 1, ("invalid publication fixture", index))
# Python checks the stored digests match. The target binary also binds
# them to the original Go journal payload, even for a ready checkpoint.
for stage in ("ready", "patch"):
    changed = publication(stage)
    changed["pending"]["abc"]["Changes"]["readme.md"] = "different content\n"
    check(changed, 1, ("modified journal", stage))
for status in ("closed", "merged"):
    terminal = fixtures["terminal_snapshot"](status)
    check(terminal, 0, ("terminal PR", status))
    check(dict(terminal, schema_version=5), 1, ("legacy attempt", status))
    terminal["tasks"][0]["pr_number"] += 1
    check(terminal, 1, ("mismatched PR", status))
print("Offline checker validated publication proofs and journal digests")

bound = fixtures["bound_snapshot"]
for stage in ("ref", "patch", "awaiting_approval", "ready"):
    check(bound(stage), 0, ("bound correction", stage))
check(bound(pin_journal=False), 0, "unchanged journal with matching numeric proof")
check(dict(publication("patch"), schema_version=8), 0, "unbound legacy correction proof")
check(dict(fixtures["live_upgrade_snapshot"](), schema_version=8, pr_bindings={}), 0, "unclaimed PR")
for index, data in enumerate(fixtures["invalid_binding_snapshots"]()):
    check(data, 1, ("invalid PR binding", index))
print("Offline checker validated PR identities and legacy proofs")

review = fixtures["review_snapshot"]
for state in (review(), review(True), fixtures["review_history_snapshot"]()):
    check(state, 0, "review candidate or its attempt record")
for index, data in enumerate(fixtures["invalid_review_snapshots"]()):
    check(data, 1, ("invalid review retry state", index))
modified = review(True)
changes = modified["review_candidates"]["abc"]["changes"]
changes[next(iter(changes))] += "changed after authorization\n"
check(modified, 1, "review candidate digest changed")
print("Offline checker validated failed and authorized review candidates")

review_flag = "-check-restore-review"
ops = fixtures["ops"]
for state in (dict(mode="live", paused=False, tasks=[]), fixtures["inflight_snapshot"](),
              fixtures["live_upgrade_snapshot"](),
              review(True), schedule(version=9), schedule(max_new_tasks=2),
              publication("awaiting_approval"), publication("ready"), dict(publication("patch"), schema_version=7),
              bound()):
    source = json.dumps(state).encode()
    restored = json.loads(ops.restore_bytes(state, source))
    assert restored["schema_version"] == 10 and restored["restore_source_schema"] == state.get("schema_version", 0)
    check(state, 1, "missing restore review", review_flag)
    check(restored, 0, "live restore review", review_flag)
    for envelope in (7, 8, 9):
        if restored["restore_source_schema"] <= envelope:
            check(dict(restored, schema_version=envelope), 0, "legacy restore envelope", review_flag)
    check(dict(restored, paused=False), 1, "unsafe restore unpause", review_flag)
post_migration = dict(restored)
del post_migration["restore_source_schema"]
check(post_migration, 0, "migrated review", review_flag)
check(dict(post_migration, schema_version=6), 1, "unsafe review on old schema")
check(dict(state, restore_source_schema=7), 1, "unbound restore wrapper")
check(dict(restored, schema_version=9, restore_source_schema=10), 1, "newer source in older wrapper", review_flag)
for version in (True, None, "6", 0.0, 5, -1, 7, 11):
    check(dict(restored, restore_source_schema=version), 1, ("invalid restore source", version), review_flag)
for field in ("id", "source_sha256", "restored_at", "spent_usd", "webhooks", "interrupted_calls"):
    incomplete = dict(restored["restore_review"])
    del incomplete[field]
    check(dict(restored, restore_review=incomplete), 1, ("missing review field", field), review_flag)
print("Offline checker enforced restore review on old and current live states")
PY

echo 'Checking read-only file credentials'
mkdir -m 0755 "$scratch/secrets"
printf '%s\n' "$FORGEPILOT_TOKEN" > "$scratch/secrets/dashboard"
chmod 0644 "$scratch/secrets/dashboard"
FORGEPILOT_TOKEN='' FORGEPILOT_SECRETS_DIR="$scratch/secrets" \
  FORGEPILOT_TOKEN_FILE=/run/secrets/forgepilot/dashboard \
  "${dc[@]}" -f compose.secrets.yaml up -d --wait --wait-timeout 90
check_dashboard demo > "$scratch/after"
cmp "$scratch/before" "$scratch/after"

echo 'Starting live stack with dummy credentials and automatic scans disabled'
export FORGEPILOT_DOCKER_SOCKET=/var/run/docker.sock
unset FORGEPILOT_RUNNER_PROBE
export FORGEPILOT_DOCKER_GID
FORGEPILOT_DOCKER_GID="$(stat -c %g "$FORGEPILOT_DOCKER_SOCKET")"
export FORGEPILOT_GITHUB_TOKEN="fake-github-$project" FORGEPILOT_MODEL_KEY="fake-model-$project"
export FORGEPILOT_CONFIG="$scratch/live.json"
export FORGEPILOT_SECRETS_DIR="$scratch/secrets"
export TEST_CRITIC_KEY="fake-critic-$project"
printf '%s\n' "$TEST_CRITIC_KEY" > "$scratch/secrets/provider-critic"
chmod 0644 "$scratch/secrets/provider-critic"
cat > "$FORGEPILOT_CONFIG" <<'JSON'
{
  "mode": "live", "scan_minutes": 0, "scanners": [],
  "model_endpoint": "https://model.invalid/v1", "model": "offline",
  "model_providers": [{"id":"critic","endpoint":"https://critic.invalid/v1"}],
  "agents": {"reviewer":{"model":"other","provider":"critic"}},
  "sandbox": {"cpu":1.5,"memory_mib":768,"pids":96,"slots":1},
  "input_per_million_usd": 1, "output_per_million_usd": 2,
  "repositories": [{
    "name": "sample/offline", "base": "main", "paths": ["src/"],
    "test_image": "alpine:3.22", "test_command": ["sh", "check.sh"]
  }]
}
JSON
chmod 0644 "$FORGEPILOT_CONFIG"
docker pull alpine:3.22
dc+=(-f compose.live.yaml -f compose.secrets.yaml)
"${dc[@]}" build
control+=(-config /etc/forgepilot/config.json -runner-socket /run/forgepilot/runner.sock)
if diagnostic=$(FORGEPILOT_GITHUB_TOKEN_FILE=/run/secrets/forgepilot/private-test-file \
  "${dc[@]}" "${preflight[@]}" "${control[@]}" 2>&1); then
  echo 'Accepted conflicting GitHub credentials' >&2
  exit 1
fi
[[ $diagnostic == *'Control preflight: '* && $diagnostic == *GitHub* ]]
for marker in private-test-file "$FORGEPILOT_GITHUB_TOKEN" "$FORGEPILOT_TOKEN" "$FORGEPILOT_MODEL_KEY" "$TEST_CRITIC_KEY"; do
  [[ $diagnostic != *"$marker"* ]]
done
if diagnostic=$(FORGEPILOT_APP_ID=908172635 "${dc[@]}" "${preflight[@]}" "${control[@]}" 2>&1); then
  echo 'Accepted a GitHub token alongside App credentials' >&2
  exit 1
fi
[[ $diagnostic == *'Control preflight: '* && $diagnostic == *'GitHub App, never both'* ]]
[[ $diagnostic != *908172635* && $diagnostic != *"$FORGEPILOT_GITHUB_TOKEN"* ]]
"${dc[@]}" "${preflight[@]}" "${control[@]}"
"${dc[@]}" "${preflight[@]}" runner -doctor -config /etc/forgepilot/config.json
FORGEPILOT_RUNNER_PROBE=cli "${dc[@]}" "${preflight[@]}" runner -doctor -config /etc/forgepilot/config.json
if FORGEPILOT_RUNNER_PROBE=invalid "${dc[@]}" "${preflight[@]}" runner -doctor -config /etc/forgepilot/config.json; then
  echo 'Runner accepted an invalid Docker readiness mode' >&2
  exit 1
fi
"${dc[@]}" up -d --no-build --wait --wait-timeout 120
check_dashboard live
check_service runner
"${dc[@]}" exec -T runner sh -ec '
  test -S /var/run/docker.sock
  test "$FORGEPILOT_RUNNER_PROBE" = engine
  test ! -e /run/secrets/forgepilot/provider-critic
  test -S /run/forgepilot/runner.sock
  if env | grep -Eq "^FORGEPILOT_.*(TOKEN|KEY)="; then exit 1; fi
'
"${dc[@]}" exec -T forgepilot sh -ec '
  test -S /run/forgepilot/runner.sock
  test -n "$FORGEPILOT_GITHUB_TOKEN"
  test -r /run/secrets/forgepilot/provider-critic
  test -n "$FORGEPILOT_MODEL_KEY"
'

# The probe gets the same UID and read-only IPC volume as the API. It has
# neither network access nor a Docker socket nor the API's environment.
ipc="$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/run/forgepilot"}}{{.Name}}{{end}}{{end}}' "$("${dc[@]}" ps -q forgepilot)")"
[[ "$ipc" == "${project}_ipc" ]]
docker run --rm -i --network none --read-only --user 10001:10001 \
  --cap-drop ALL --security-opt no-new-privileges \
  --mount "type=volume,src=$ipc,dst=/run/forgepilot,readonly" \
  python:3.13-alpine python -I - > "$scratch/runner-requests" <<'PY'
import http.client
import json
import re
import socket

def run(command, script, expected):
    conn = http.client.HTTPConnection("localhost", timeout=60)
    conn.sock = socket.socket(socket.AF_UNIX)
    conn.sock.settimeout(60)
    conn.sock.connect("/run/forgepilot/runner.sock")
    data = {"image": "alpine:3.22", "command": command, "files": {"check.sh": script}}
    conn.request("POST", "/v1/test?probe=forgepilot-log-probe", json.dumps(data),
                 {"Content-Type": "application/json", "X-Request-ID": "forgepilot-log-probe"})
    response = conn.getresponse()
    body = response.read()
    conn.close()
    assert response.status == expected, (response.status, body[:300])
    request_id = response.getheader("X-Request-ID")
    assert re.fullmatch("[0-9a-f]{32}", request_id)
    print(response.status, request_id)
    return body

command = ["sh", "check.sh"]
smoke = """
set -eu
test "$(id -u)" -ne 0
test ! -e /var/run/docker.sock
test ! -e /run/forgepilot/runner.sock
test ! -e /run/secrets/forgepilot/provider-critic
if test -r /sys/fs/cgroup/memory.max; then test "$(cat /sys/fs/cgroup/memory.max)" = 805306368; fi
if test -r /sys/fs/cgroup/pids.max; then test "$(cat /sys/fs/cgroup/pids.max)" = 96; fi
if env | grep -q '^FORGEPILOT_'; then exit 1; fi
echo isolated-ok
"""
passed = json.loads(run(command, smoke, 200))
assert passed["passed"] is True and "isolated-ok" in passed["output"], passed
failed = json.loads(run(command, "exit 23", 422))
assert failed["passed"] is False, failed
run(["sh", "-c", "echo unlisted"], smoke, 403)
PY

echo 'Verifying structured control and runner logs against real response IDs'
python3 -I - "$scratch/runner-requests" "$("${dc[@]}" ps -q forgepilot)" "$("${dc[@]}" ps -q runner)" <<'PY'
import http.client
import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path

expected = {}
for line in Path(sys.argv[1]).read_text().splitlines():
    status, request_id = line.split()
    expected[request_id] = ("runner", "POST", "/v1/test", int(status))
assert sorted(v[-1] for v in expected.values()) == [200, 403, 422]

marker = "forgepilot-log-probe"
for method, path, route, code in [
    ("GET", "/api/v1/access/me", "/api/access/me", 200),
    ("POST", f"/api/v1/tasks/{marker}/{marker}?key={marker}", "/api/tasks/{id}/{action}", 401),
]:
    conn = http.client.HTTPConnection("127.0.0.1", int(os.environ["FORGEPILOT_PORT"]), timeout=10)
    token = os.environ["FORGEPILOT_TOKEN"] if code == 200 else marker
    conn.request(method, path, None if code == 200 else json.dumps({"title": marker}),
                 {"Content-Type": "application/json", "Authorization": "Bearer " + token,
                  "X-Request-ID": marker, "User-Agent": marker})
    response = conn.getresponse()
    request_id = response.getheader("X-Request-ID")
    body = json.loads(response.read())
    conn.close()
    assert response.status == code and re.fullmatch("[0-9a-f]{32}", request_id)
    if code == 401:
        assert body["request_id"] == request_id
    assert request_id not in expected
    expected[request_id] = ("control", method, route, code)

private = [marker, "sample/offline", "sample/draft", "model.invalid", "critic.invalid",
           "alpine:3.22", "check.sh", "isolated-ok", "unlisted", "Bearer ", "https://", "?"]
private.extend(os.environ[k] for k in ("FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN",
                                        "FORGEPILOT_MODEL_KEY", "TEST_CRITIC_KEY"))
base = {"time", "level", "msg", "service"}
http_fields = base | {"request_id", "method", "route", "status", "duration_ms"}
for _ in range(20):
    found = set()
    for service, container in zip(("control", "runner"), sys.argv[2:]):
        raw = subprocess.check_output(["docker", "logs", container], stderr=subprocess.STDOUT, text=True, timeout=10)
        assert not any(value in raw for value in private), "application log exposed private data"
        for line in raw.splitlines():
            row = json.loads(line)
            assert row["service"] == service
            if service == "runner" and row["msg"] == "service_failed" and "reason" in row:
                assert row["level"] == "ERROR" and set(row) == base | {"reason"}
                assert row["reason"] in {"daemon", "cpu", "image", "timeout", "canceled", "listen", "unknown"}
            else:
                assert set(row) in (base, http_fields)
            key = row.get("request_id")
            if key not in expected:
                continue
            assert key not in found
            assert row["msg"] == "http_request"
            assert (service, row["method"], row["route"], row["status"]) == expected[key]
            assert row["level"] == ("WARN" if row["status"] >= 400 else "INFO")
            assert isinstance(row["duration_ms"], int) and row["duration_ms"] >= 0
            found.add(key)
    if found == expected.keys():
        break
    time.sleep(.25)
else:
    raise AssertionError("missing correlated HTTP traces")
PY

echo 'Checking runner failure detection and recovery'
"${dc[@]}" stop runner
wait_ready() {
  local expected=$1
  for _ in {1..35}; do
    if [[ "$(curl -sS --max-time 3 -o /dev/null -w '%{http_code}' "http://127.0.0.1:$FORGEPILOT_PORT/readyz")" == "$expected" ]]; then return 0; fi
    sleep 1
  done
  echo "Readiness did not reach HTTP $expected" >&2
  return 1
}
wait_ready 503
python3 -I - <<'PY'
import http.client
import json
import os
import time

def stopped_runner():
    conn = http.client.HTTPConnection("127.0.0.1", int(os.environ["FORGEPILOT_PORT"]), timeout=10)
    conn.request("GET", "/api/v1/runner", headers={"Authorization": "Bearer " + os.environ["FORGEPILOT_TOKEN"]})
    result = conn.getresponse()
    assert result.status == 200
    runner = json.loads(result.read())
    conn.close()
    assert not runner["ready"] and runner["status"] == "unavailable" and not runner["storage_fault"]
    assert runner["checks"] >= runner["failed_checks"] >= runner["consecutive_failures"] > 0
    return runner

# A probe already in flight at SIGTERM can receive a final HTTP 503.
# The API reports cached observations. Only the next 10 s probe must
# observe the missing socket, with up to 8 s for probe completion.
runner = stopped_runner()
if runner["reason"] != "unreachable":
    previous = runner["checks"]
    deadline = time.monotonic() + 25
    while runner["checks"] == previous and time.monotonic() < deadline:
        time.sleep(.5)
        runner = stopped_runner()
    assert runner["checks"] > previous, "runner probe did not advance after stop"
assert runner["reason"] == "unreachable", "stopped runner was not classified as unreachable"
PY
"${dc[@]}" start runner
wait_ready 200
check_dashboard live recovered

echo 'Checking a paused live restore with no tasks, scans or external services'
python3 -I -B - "${dc[@]}" <<'PY'
from datetime import datetime, timedelta, timezone
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

dc = sys.argv[1:]
root = os.environ["FORGEPILOT_TOKEN"]
project = dc[dc.index("--project-name") + 1]

def api(path, data=None, token=root, expected=200):
    conn = http.client.HTTPConnection("127.0.0.1", int(os.environ["FORGEPILOT_PORT"]), timeout=10)
    conn.request("GET" if data is None else "POST", "/api/v1/" + path,
                 None if data is None else json.dumps(data),
                 {"Content-Type": "application/json", "Authorization": "Bearer " + token})
    response = conn.getresponse()
    raw = response.read()
    conn.close()
    assert response.status == expected, (path, response.status)
    if expected == 200:
        return raw if path == "metrics" else json.loads(raw)

def compose(*args):
    p = subprocess.run([*dc, *args], capture_output=True, timeout=180)
    assert p.returncode == 0, ("Compose failed", args[0])
    return p.stdout

def deploy(*args, reject=False):
    # The helper uses the matching project and socket from this test only.
    # No inherited Compose files, .env, backup metadata or upgrade images.
    env = {k: v for k, v in os.environ.items() if k.startswith("FORGEPILOT_") or k in ("PATH", "HOME")}
    env["COMPOSE_PROJECT_NAME"] = project
    p = subprocess.run(["sh", "scripts/deploy.sh", "live", *args, "--secrets"], cwd=directory, env=env,
                       capture_output=True, timeout=180)
    assert root.encode() not in p.stdout + p.stderr
    if reject:
        assert p.returncode == 1 and b"Legacy restore requires" in p.stderr
    else:
        assert p.returncode == 0, ("live operation failed", args[0])

with tempfile.TemporaryDirectory() as directory:
    Path(directory, "scripts").mkdir()
    for file in ("compose.yaml", "compose.live.yaml", "compose.secrets.yaml", "scripts/maintenance.py",
                 "scripts/deploy.sh", "scripts/state-fields.json"):
        shutil.copyfile(file, Path(directory, file))
    assert not api("restore-review")["required"] and not api("state")["tasks"]
    # Run the same post-build upgrade checks using the already built images.
    # Only the one-off services see the alternate bind source. A missing
    # test image must fail locally, without touching either running service.
    ids = [compose("ps", "-q", service) for service in ("forgepilot", "runner")]
    before = compose("exec", "-T", "forgepilot", "cat", "/var/lib/forgepilot/live.json")
    config = json.loads(Path(os.environ["FORGEPILOT_CONFIG"]).read_bytes())
    config["repositories"][0]["test_image"] = project + ":missing"
    candidate = Path(directory, "candidate.json")
    candidate.write_text(json.dumps(config))
    candidate.chmod(0o644)
    check = ('import runpy, sys; deployment = runpy.run_path("scripts/maintenance.py")["Deployment"]; '
             'deployment("live", sys.argv[1:]).preflight()')
    result = subprocess.run([sys.executable, "-I", "-B", "-c", check, *dc[2:]], cwd=directory,
                            env=dict(os.environ, FORGEPILOT_CONFIG=str(candidate)), capture_output=True, timeout=120)
    diagnostic = result.stdout + result.stderr
    assert result.returncode == 1 and b"Control preflight passed." in diagnostic
    assert b"Runner preflight:" in diagnostic and b"test_image" in diagnostic
    for key in ("FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN", "FORGEPILOT_MODEL_KEY", "TEST_CRITIC_KEY"):
        assert os.environ[key].encode() not in diagnostic
    assert not Path(directory, "backups").exists()
    assert ids == [compose("ps", "-q", service) for service in ("forgepilot", "runner")]
    assert before == compose("exec", "-T", "forgepilot", "cat", "/var/lib/forgepilot/live.json")
    assert api("runner")["ready"]
    # A same-path atomic replacement updates the directory mount but the
    # running API retains the former model key. Exercise the real validation
    # guard with two disposable markers only; no model requests are sent.
    api("pause", {"paused": True})
    prior = os.environ["TEST_CRITIC_KEY"]
    replacement = "replacement-" + project
    location = Path(os.environ["FORGEPILOT_SECRETS_DIR"], "provider-critic")
    with tempfile.NamedTemporaryFile(dir=location.parent, delete=False) as updated:
        staged = Path(updated.name)
        updated.write((replacement + "\n").encode())
    try:
        staged.chmod(0o644)
        staged.replace(location)
    finally:
        staged.unlink(missing_ok=True)
    draft = json.loads(Path(os.environ["FORGEPILOT_CONFIG"]).read_bytes())
    def check_loaded(key, status):
        api("config/validate", dict(draft, model="mistake-" + key), expected=status)
    check_loaded(prior, 409)
    check_loaded(replacement, 200)
    # Seed only this disposable volume, without making a GitHub request.
    # The cooldown belongs to the volume, independent of the JSON backup.
    assert "github_retry_at" not in api("allowance")
    until = (datetime.now(timezone.utc) + timedelta(minutes=45)).strftime("%Y-%m-%dT%H:%M:%SZ")
    marker = "/var/lib/forgepilot/live.github-cooldown"
    compose("exec", "-T", "forgepilot", "sh", "-ec", 'umask 077; set -C; echo "$1" > "$2"',
            "seed", json.dumps(until), marker)

    def check_cooldown(gate):
        allowance = api("allowance")
        assert allowance["queue_status"] == gate and allowance["github_retry_at"] == until
        seconds = re.search(rb"^forgepilot_github_cooldown_seconds (\S+)$", api("metrics"), re.M)
        assert seconds and 0 < float(seconds[1]) <= 2701
        assert compose("exec", "-T", "forgepilot", "cat", marker) == (json.dumps(until) + "\n").encode()

    deploy("reload")
    assert all(compose("ps", "-q", service) != cid for service, cid in zip(("forgepilot", "runner"), ids))
    assert api("state")["paused"] and api("runner")["ready"]
    check_cooldown("paused")
    check_loaded(prior, 200)
    check_loaded(replacement, 409)
    assert not Path(directory, "backups").exists()
    api("pause", {"paused": False})
    print("Same-path credential replacement loaded on the existing images")
    deploy("backup")
    backup, = Path(directory, "backups").glob("live-*.json")
    raw = backup.read_bytes()
    assert not json.loads(raw)["paused"]
    assert json.dumps(until).encode() not in raw
    compose("down")
    deploy("restore", backup, "--legacy-restore", reject=True)
    deploy("restore", backup)
    assert backup.read_bytes() == raw
    compose("up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120")
    review = api("restore-review")
    check_cooldown("paused")
    assert review["required"] and re.fullmatch("[0-9a-f]{32}", review["id"])
    assert review["source_sha256"] == hashlib.sha256(raw).hexdigest()
    stored = json.loads(compose("exec", "-T", "forgepilot", "cat", "/var/lib/forgepilot/live.json"))
    assert stored["schema_version"] == 10 and "restore_source_schema" not in stored and "restore_review" in stored
    for view in ("state", "state?view=summary"):
        state = api(view)
        assert state["paused"] and state["restore_required"] and "restore_review" not in state
        assert review["id"] not in json.dumps(state) and review["source_sha256"] not in json.dumps(state)
    api("pause", {"paused": False}, expected=409)
    confirm = {"id": review["id"], "github_checked": True, "billing_checked": True, "queue_checked": True}
    wrong = ("0" if review["id"][0] != "0" else "1") + review["id"][1:]
    api("restore-review", dict(confirm, id=wrong), expected=409)
    operator = api("access/tokens", {"name": "Restore test", "role": "operator", "days": 1})["token"]
    api("restore-review", token=operator, expected=403)
    api("restore-review", confirm, operator, 403)
    api("pause", {"paused": False}, operator, 409)
    compose("up", "-d", "--no-build", "--pull", "never", "--no-deps", "--force-recreate",
            "--wait", "--wait-timeout", "120", "forgepilot")
    assert api("restore-review")["id"] == review["id"]
    check_cooldown("paused")
    # Rebuild the two containers from local images only. The deployment
    # directory contains no Dockerfile or source, and uses file credentials.
    compose("down")
    deploy("up", "--prebuilt")
    assert api("restore-review")["id"] == review["id"]
    assert api("state")["paused"] and api("runner")["ready"]
    api("pause", {"paused": False}, expected=409)
    check_cooldown("paused")
    api("restore-review", confirm)
    assert not api("restore-review")["required"]
    state = api("state")
    assert state["paused"] and not state.get("restore_required") and not state["tasks"]
    api("pause", {"paused": False})
    assert not api("state")["paused"]
    check_cooldown("github")
PY
echo 'Compose smoke tests passed'
