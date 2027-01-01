"""Run two locally built controllers against one disposable volume and a loopback planner."""

import argparse
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import math
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import threading
import time
from urllib.error import HTTPError, URLError
from urllib.request import build_opener, ProxyHandler, Request


class Planner(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        job = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if (self.path != "/v1/chat/completions" or self.headers.get("Authorization") != "Bearer local-model"
                or job.get("model") != "coverage-planner"):
            self.send_error(400)
            return
        self.server.calls += 1
        n = self.server.calls
        # The oldest call reports a hit. Even calls explicitly report zero,
        # and the other odd calls omit the cache fields entirely.
        usage = {"prompt_tokens": 20, "completion_tokens": 5}
        if n == 1 or n % 2 == 0:
            usage["prompt_tokens_details"] = {"cached_tokens": 8 if n == 1 else 0}
        plan = {"steps": [{"title": "Confirm totals"}, {"title": "Check restart", "depends_on": [1]}]}
        body = json.dumps({"choices": [{"finish_reason": "stop", "message": {"content": json.dumps(plan)}}],
                           "usage": usage}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


@contextmanager
def controller(binary, root, env):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        address = "127.0.0.1:" + str(sock.getsockname()[1])
    url = "http://" + address
    cmd = [binary, "-listen", address, "-config", root / "config.json", "-data", root / "data",
           "-runner-socket", root / "absent.sock"]
    client = build_opener(ProxyHandler({}))
    headers = {"Authorization": "Bearer " + env["FORGEPILOT_TOKEN"], "Content-Type": "application/json"}

    def api(route, body=None):
        request = Request(url + "/api/v1/" + route, None if body is None else json.dumps(body).encode(), headers)
        with client.open(request, timeout=10) as response:
            return json.load(response)

    with (root / "control.log").open("wb") as log, subprocess.Popen(cmd, env=env, stdout=log, stderr=log) as proc:
        try:
            for _ in range(150):
                if proc.poll() is not None:
                    raise RuntimeError((root / "control.log").read_text(errors="replace")[-500:])
                try:
                    with client.open(url + "/healthz", timeout=1):
                        break
                except URLError:
                    time.sleep(.1)
            else:
                raise RuntimeError("control did not start")
            yield api
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    proc.kill()


def exercise(previous, current, root, mock):
    env = {k: os.environ[k] for k in ("PATH", "SystemRoot", "TEMP", "TMP") if k in os.environ}
    env.update(FORGEPILOT_TOKEN=secrets.token_hex(32), FORGEPILOT_GITHUB_TOKEN="local-forge",
               FORGEPILOT_MODEL_KEY="local-model")
    cfg = json.loads((Path(__file__).resolve().parents[1] / "config.example.json").read_bytes())
    cfg.update(model_endpoint=f"http://127.0.0.1:{mock.server_port}/v1", scan_minutes=0, model="writer",
               review_model="critic", input_per_million_usd=2, output_per_million_usd=10)
    cfg["repositories"][0]["name"] = "example/coverage"
    cfg["agents"]["planner"].update(enabled=True, model="coverage-planner")
    (root / "config.json").write_text(json.dumps(cfg), encoding="utf8")
    state = root / "data" / "live.json"
    brief = {"repo": "example/coverage", "title": "Check token coverage across an upgrade"}

    def preview(api):
        return {"day": api("state")["day"], "offer": api("goals/plan/preview", brief)}

    def submit(api, quote):
        offer = quote["offer"]
        body = dict(brief, revision=offer["revision"], confirm=True, idempotency_key=secrets.token_hex(16))
        before = mock.calls
        try:
            response = api("goals/plan", body)
        except HTTPError as err:
            if err.code != 409:
                raise
            # Renew only a rejected, uncharged quote across the controller's UTC day boundary.
            with err:
                assert json.load(err)["error"] == "需求、进程、日期、配置或规划记录范围已变化，请先核对原请求和费用，再重新预览估价"
            today = api("state")["day"]
            assert today > quote["day"], "unexpected quote conflict on the same UTC day"
            assert mock.calls == before
            fresh = api("goals/plan/preview", brief)
            assert fresh["revision"] != offer["revision"]
            assert fresh == dict(offer, revision=fresh["revision"])
            quote.update(day=today, offer=fresh)
            body["revision"] = fresh["revision"]
            response = api("goals/plan", body)
        assert mock.calls == before + 1
        assert not response.get("estimated") and not response.get("replayed")
        return body

    def check_binary(binary, ok):
        raw = state.read_bytes()
        for flag in ("-check-state", "-check-token-archive"):
            p = subprocess.run([binary, flag, "live"], input=raw, env=env, capture_output=True, timeout=15)
            assert p.returncode == (0 if ok else 1), (binary.name, flag, p.returncode)
        assert state.read_bytes() == raw

    def history(api, calls, reported):
        data = api("tokens/history")
        rows = data["rows"]
        assert not data["partial"] and all(r["kind"] == "planning" for r in rows)
        assert sum(r["calls"] for r in rows) == mock.calls == calls
        assert sum(r["archived"] for r in rows) == calls - 64
        assert sum(r["input"] + r["output"] for r in rows) == calls * 25
        assert sum(r["read"] for r in rows) == 8
        assert math.isclose(sum(r["cost_usd"] for r in rows), calls * .00009)
        if reported is None:
            assert all("cache_coverage" not in r for r in rows)
            assert all("archived_usage" not in r for r in rows)
        else:
            for row in rows:
                n = row["archived"]
                if not n:
                    assert "archived_usage" not in row
                    continue
                details = row["archived_usage"]
                assert (details["input"], details["output"]) == (20*n, 5*n)
                assert math.isclose(details["cost_usd"], n * .00009)
            assert sum(r.get("cache_coverage", {}).get("known", 0) for r in rows) == calls - 1
            assert sum(r.get("cache_coverage", {}).get("reported", 0) for r in rows) == reported
        return rows

    with controller(previous, root, env) as api:
        # One quote per UTC day up to the first eviction. Each individual
        # confirmation still uses a unique key, including across midnight.
        quote = preview(api)
        for _ in range(65):
            last = submit(api, quote)
        history(api, 65, None)
    check_binary(previous, True)
    check_binary(current, True)
    with controller(current, root, env) as api:
        history(api, 65, 32)
        assert api("goals/plan", last)["replayed"]
        history(api, 65, 32)
    check_binary(previous, True)
    print("The old volume has 65 calls with 32/64 retained splits and one unknown. Read and replay preserve rollback.")
    with controller(current, root, env) as api:
        submit(api, preview(api))
        last = submit(api, preview(api))
        rows = history(api, 67, 33)
    archive = json.loads(state.read_bytes())["token_archive"]["rows"]
    assert all("archived_usage" not in r for r in archive)
    assert sum(r["calls"] for r in archive) == 3
    assert sum(r.get("cache_coverage", {}).get("known", 0) for r in archive) == 2
    assert sum(r.get("cache_coverage", {}).get("reported", 0) for r in archive) == 1
    check_binary(previous, False)
    check_binary(current, True)
    with controller(current, root, env) as api:
        assert api("goals/plan", last)["replayed"]
        assert history(api, 67, 33) == rows
    print("The upgraded volume retains 67 calls, 1675 tokens, 33/66 splits and one unknown after restart. Old reader rejected.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("previous", type=Path, help="local ForgePilot 1.104.0 binary")
    parser.add_argument("current", type=Path, help="local candidate binary")
    args = parser.parse_args()
    if not __debug__:
        raise RuntimeError("assertions must be enabled")
    with tempfile.TemporaryDirectory() as tmp, HTTPServer(("127.0.0.1", 0), Planner) as server:
        server.calls = 0
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            exercise(args.previous.resolve(), args.current.resolve(), Path(tmp), server)
        finally:
            server.shutdown()
            worker.join()
