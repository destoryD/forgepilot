"""Optional ForgePilot cloud Agent SDK gateway. Read credentials only at startup."""
import asyncio
import hashlib
import hmac
import json
import re
import sys
from pathlib import Path
from urllib.parse import urlsplit

import uvicorn
from starlette.applications import Starlette
from starlette.responses import JSONResponse
from starlette.routing import Route

from providers import BASES, Target, UnsupportedSettings, invoke, unique

ALIAS = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}")
MODEL_ID = re.compile(ALIAS.pattern + r"(?:@[0-9a-f]{64})?")
MAX_BODY = 2 << 20
# Matches maxResponse in internal/agent/client.go, including JSON escaping.
MAX_RESPONSE = 256 << 10


def bound_alias(name, target):
    """Identify an exact public deployment mapping, independent of key rotation."""
    identity = ["forgepilot.agent.v1", name, target.sdk, target.model, target.base_url]
    encoded = json.dumps(identity, separators=(",", ":"), ensure_ascii=True).encode("ascii")
    return name + "@" + hashlib.sha256(encoded).hexdigest()


def secret(root, name):
    if not isinstance(name, str) or not ALIAS.fullmatch(name):
        raise ValueError("invalid credential reference")
    value = (root / name).read_text(encoding="ascii").strip()
    if not re.fullmatch(r"[!-~]{16,4096}", value):
        raise ValueError("invalid credential file")
    return value


def valid_output_limit(value):
    return type(value) is int and 1 <= value <= 65536


def load(config, secrets):
    token = secret(secrets, "gateway")
    mappings = json.loads(config.read_text(encoding="utf8"), object_pairs_hook=unique)
    if not isinstance(mappings, dict) or not 1 <= len(mappings) <= 64:
        raise ValueError("configure between 1 and 64 aliases")
    targets = {}
    for name, spec in mappings.items():
        if (not ALIAS.fullmatch(name) or not isinstance(spec, dict)
                or set(spec) - {"sdk", "model", "credential", "base_url", "pin", "max_output_tokens"}
                or type(spec.get("pin", False)) is not bool):
            raise ValueError("invalid deployment mapping")
        if "max_output_tokens" in spec and not valid_output_limit(spec["max_output_tokens"]):
            raise ValueError("invalid alias output limit")
        sdk, model = spec["sdk"], spec["model"]
        if sdk not in BASES or not isinstance(model, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}", model):
            raise ValueError("invalid SDK or model")
        if model.startswith("REPLACE_") and model.endswith("_MODEL_ID"):
            raise ValueError("replace example model ID")
        base = spec.get("base_url", BASES[sdk]).rstrip("/")
        parsed = urlsplit(base)
        if (parsed.scheme != "https" or not parsed.hostname or parsed.username is not None
                or "?" in base or "#" in base or "\\" in base or not base.isascii()
                or any(ord(c) <= 32 for c in base) or parsed.port == 0):
            raise ValueError("invalid upstream base URL")
        key = secret(secrets, spec["credential"])
        if hmac.compare_digest(key, token):
            raise ValueError("use separate gateway and upstream keys")
        target = Target(sdk, model, base, key, max_output_tokens=spec.get("max_output_tokens"))
        # A pinned deployment accepts only its bound name. Never expose a
        # second, floating name which could bypass the deployment check.
        targets[bound_alias(name, target) if spec.get("pin") else name] = target
    return token, targets


def valid_job(data):
    if not isinstance(data, dict):
        return False
    fields = {"instructions", "model", "input", "max_output_tokens"}
    if not fields <= data.keys() or data.keys() - fields - {"temperature", "top_p"}:
        return False
    if not all(isinstance(data[k], str) and data[k].strip() for k in ("instructions", "model", "input")):
        return False
    if not valid_output_limit(data["max_output_tokens"]):
        return False
    if "temperature" in data and "top_p" in data:
        return False
    for key in ("temperature", "top_p"):
        if key in data and (type(data[key]) not in (int, float) or not 0 <= data[key] <= 1):
            return False
    return bool(MODEL_ID.fullmatch(data["model"]))


def app_for(token, targets, run=invoke, concurrency=4):
    active = 0
    readers = asyncio.Semaphore(concurrency)
    pinned = {name.partition("@")[0] for name in targets if "@" in name}

    def reply(body, code=200):
        return JSONResponse(body, status_code=code, headers={"Cache-Control": "no-store"})

    def authorized(request):
        values = request.headers.getlist("authorization")
        return (len(values) == 1 and not request.url.query and
                hmac.compare_digest(values[0].encode("latin1"), b"Bearer " + token.encode("ascii")))

    async def models(request):
        if not authorized(request):
            return reply({"status": "rejected"}, 401)
        catalog = []
        for name, target in sorted(targets.items()):
            entry = {"id": name}
            if target.max_output_tokens is not None:
                entry["max_output_tokens"] = target.max_output_tokens
            catalog.append(entry)
        return reply({"data": catalog})

    async def runs(request):
        nonlocal active
        if not authorized(request):
            return reply({"status": "rejected"}, 401)
        # Bound the number of buffered requests separately. A stale binding
        # must never turn into a retryable 429 merely because SDK slots are full.
        try:
            async with asyncio.timeout(15), readers:
                buf = bytearray()
                async for chunk in request.stream():
                    if len(buf) + len(chunk) > MAX_BODY:
                        return reply({"status": "rejected"}, 413)
                    buf.extend(chunk)
                data = json.loads(buf.decode(), object_pairs_hook=unique)
                if not valid_job(data):
                    return reply({"status": "rejected"}, 400)
                model = data["model"]
                if model not in targets:
                    stale = "@" in model or model in pinned
                    return reply({"status": "rejected"}, 412 if stale else 400)
                # Do not silently lower the requested cap. A configuration
                # mismatch must remain non-retryable even while all slots are busy.
                limit = targets[model].max_output_tokens
                if limit is not None and data["max_output_tokens"] > limit:
                    return reply({"status": "rejected"}, 422)
                data["input"].encode()
                data["instructions"].encode()
        except (ValueError, RecursionError, TimeoutError):
            return reply({"status": "rejected"}, 400)
        if active >= concurrency:
            return reply({"status": "rejected"}, 429)
        active += 1
        try:
            # From here on a billable request may have been sent. A timeout or
            # broken upstream reply must never authorize another generation.
            try:
                async with asyncio.timeout(180):
                    result = await run(targets[data["model"]], data)
                    if result.get("status") == "unknown":
                        # A verified meter does not establish a run result.
                        # Retain the existing 502 contract and omit all text.
                        return reply({"status": "unknown", "usage": result["usage"]}, 502)
                    response = reply(result)
                    if result.get("status") == "completed" and len(response.body) > MAX_RESPONSE:
                        # The control plane discards oversized bodies in full.
                        # Keep the verified meter, never a partial answer.
                        return reply({"status": "failed", "usage": result["usage"]})
                    return response
            except UnsupportedSettings:
                return reply({"status": "rejected"}, 400)
            except Exception:
                return reply({"status": "unknown"}, 502)
        finally:
            active -= 1

    async def health(request):
        return reply({"ready": True})

    app = Starlette(routes=[Route("/healthz", health), Route("/models", models),
                            Route("/runs", runs, methods=["POST"])])
    app.router.redirect_slashes = False
    return app


def main(args, config=Path("/etc/gateway/agents.json"), secrets=Path("/run/secrets")):
    resolve = len(args) == 2 and args[0] == "--resolve" and ALIAS.fullmatch(args[1])
    if args and args[0] != "--check" and not resolve:
        raise SystemExit("Usage: server.py [--check [ALIAS ...] | --resolve NAME]")
    try:
        token, targets = load(config, secrets)
    except Exception:
        raise SystemExit("Check SDK gateway aliases, model IDs, URLs and credential files.") from None
    if resolve:
        for model in targets:
            if model.partition("@")[0] == args[1]:
                print(model)
                return
        raise SystemExit("Missing SDK gateway alias")
    if args:
        missing = [str(i) for i, alias in enumerate(args[1:], 1) if alias not in targets]
        if missing:
            raise SystemExit("Missing SDK gateway alias at position " + ", ".join(missing))
        print(f"SDK gateway configuration OK ({len(targets)} aliases, {len(args)-1} checked). No model called.")
        return
    service = app_for(token, targets)
    uvicorn.run(service, host="0.0.0.0", port=9090, access_log=False, proxy_headers=False, ws="none",
                limit_concurrency=64, timeout_keep_alive=5, timeout_graceful_shutdown=185)


if __name__ == "__main__":
    main(sys.argv[1:])
