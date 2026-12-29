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
  rm -f -- "$scratch/live.json" "$scratch/empty.env" "$scratch/before" "$scratch/after" "$scratch/runner-requests" "$scratch/secrets/dashboard" "$scratch/secrets/provider-critic"
  if [[ -d "$scratch/secrets" ]]; then rmdir "$scratch/secrets"; fi
  rmdir "$scratch"
  exit "$result"
}
trap cleanup EXIT
unset FORGEPILOT_TOKEN_FILE FORGEPILOT_PRIVATE_KEY_FILE FORGEPILOT_APP_ID \
  FORGEPILOT_INSTALLATION_ID FORGEPILOT_MODEL_KEY_FILE FORGEPILOT_GITHUB_TOKEN_FILE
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
  python3 -I - "$@" <<'PY'
import http.client
import json
import os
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
    assert response.status == expected, (path, response.status, body[:200])
    return json.loads(body)

for path in ("/healthz", "/readyz"):
    assert request(path)["status"] == "ok", path
request("/api/state", expected=401)
request("/api/settings", expected=401)
request("/api/config/validate", post={}, expected=401)
mode = sys.argv[1]
settings = request("/api/settings", auth=True)
assert settings["runtime"]["auth"] and settings["config"]["mode"] == mode
for key in ("FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN", "FORGEPILOT_MODEL_KEY","TEST_CRITIC_KEY"):
    if os.environ.get(key):
        assert os.environ[key] not in json.dumps(settings), "settings exposed credentials"

# Validate an export in both modes without deploying it or contacting a provider.
draft = {
    "mode": "live", "require_approval": True, "model": "no-call",
    "model_endpoint": "https://model.invalid/v1",
    "input_per_million_usd": 1, "output_per_million_usd": 2,
    "repositories": [{"name": "sample/draft", "base": "main", "paths": ["src/"],
                      "test_image": "alpine:3.22", "test_command": ["sh", "check.sh"]}],
}
assert request("/api/config/validate", auth=True, post=draft)["message"]
request("/api/config/validate", auth=True, post={**draft, "workers": 0}, expected=409)
assert request("/api/settings", auth=True)["revision"] == settings["revision"]

overrides = {"workers": 3, "daily_tasks": 17,
             "agents": {"main":{"model":"writer","temperature":0},"planner":{"enabled":True,"model":"advisor"},"reviewer":{"model":"critic"},"repair":{"enabled":False}},
             "workflow": {"branch_group":"ci","scan_limit":3}}
if mode == "demo" and "scan" in sys.argv:
    patch = {"revision": settings["revision"], "values": overrides}
    assert request("/api/settings", auth=True, post=patch)["message"]
    settings = request("/api/settings", auth=True)
    assert settings["revision"] != patch["revision"]
state = request("/api/state", auth=True)
assert state["mode"] == mode and not state["storage_fault"]
assert state["schema_version"] == 4 and "inflight_calls" not in state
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
    assert request("/api/settings", auth=True)["revision"] == settings["revision"]
else:
    assert set(settings["overrides"]) == set(overrides) and len(settings["changes"]) == 1
    assert all(settings["config"][k] == v for k, v in overrides.items())
    assert state["workers"] == overrides["workers"] and state["daily_limit"] == overrides["daily_tasks"]
    if "scan" in sys.argv:
        assert not state["tasks"]
        request("/api/scan", auth=True, post={})
    else:
        assert len(state["tasks"] or []) == 3, "task state lost on recreation"
    deadline = time.monotonic() + 60
    while True:
        tasks = request("/api/state", auth=True)["tasks"] or []
        if len(tasks) == 3 and all(t["status"] == "pr_open" for t in tasks):
            break
        assert not any(t["status"] == "failed" for t in tasks) and time.monotonic() < deadline, tasks
        time.sleep(1)
    assert {t["source"] for t in tasks} == {"todo", "duplicate", "missing_test"}
    assert all(t["diff"] and not t["pr_url"] for t in tasks)
    assert all(t["branch"].startswith("forgepilot/ci/") for t in tasks)
    for t in tasks:
        assert [c["model"] for c in t["agent_calls"]] == ["advisor", "writer", "critic"]
        assert all(c["status"] == "simulated" and c["cost_usd"] == 0 for c in t["agent_calls"])
    print(*sorted(t["id"] for t in tasks))
PY
}

echo 'Starting demo and waiting for draft previews'
"${dc[@]}" up -d --build --wait --wait-timeout 120
check_dashboard demo scan > "$scratch/before"
previous="$("${dc[@]}" ps -q forgepilot)"
"${dc[@]}" up -d --force-recreate --wait --wait-timeout 120
[[ "$previous" != "$("${dc[@]}" ps -q forgepilot)" ]]
check_dashboard demo > "$scratch/after"
[[ -s "$scratch/before" ]]
cmp "$scratch/before" "$scratch/after"

echo 'Validating an in-flight billing snapshot through the offline image checker'
python3 -I -B - "${dc[@]}" <<'PY'
import json
import runpy
import subprocess
import sys

state = runpy.run_path("scripts/test-maintenance.py")["inflight_snapshot"]()
for version, expected in ((4, 0), (3, 1)):
    state["schema_version"] = version
    result = subprocess.run([*sys.argv[1:], "exec", "-T", "forgepilot", "forgepilot", "-check-state", "live"],
                            input=json.dumps(state).encode(), capture_output=True)
    assert result.returncode == expected, (version, result.returncode)
state["schema_version"] = 4
raw = json.dumps(state).encode()
for extra in (b'"schema_version":3', b'"INFLIGHT_CALLS":[]', b'"extra":{"id":0,"id":1}'):
    ambiguous = b"{" + extra + b"," + raw[1:]
    result = subprocess.run([*sys.argv[1:], "exec", "-T", "forgepilot", "forgepilot", "-check-state", "live"],
                            input=ambiguous, capture_output=True)
    assert result.returncode == 1, (extra, result.returncode)
print("Offline checker rejected ambiguous snapshots")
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
"${dc[@]}" up -d --build --wait --wait-timeout 120
check_dashboard live
check_service runner
"${dc[@]}" exec -T runner sh -ec '
  test -S /var/run/docker.sock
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
            assert row["service"] == service and set(row) in (base, http_fields)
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
"${dc[@]}" start runner
wait_ready 200
check_dashboard live
echo 'Compose smoke tests passed'
