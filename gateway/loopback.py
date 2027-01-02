"""Exercise Go -> gateway -> real SDK -> synthetic provider via loopback HTTP."""
import asyncio
from dataclasses import replace
import os
from pathlib import Path
import socket

from test_providers import ALIASES, MODELS, answer, target
import uvicorn
from starlette.responses import JSONResponse
from starlette.routing import Route
from server import app_for, bound_alias


async def once(pinned):
    calls = []
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        local = f"http://127.0.0.1:{port}"
        # Only this offline fixture constructs HTTP upstream targets. The
        # production loader always requires HTTPS for model credentials.
        aliases = {name: replace(target(sdk), base_url=local + "/" + name, max_output_tokens=1536)
                   for name, sdk in ALIASES.items()}
        if pinned:
            aliases = {bound_alias(name, target): target for name, target in aliases.items()}
        service = app_for("offline-gateway-test-key", aliases)

        async def provider(request):
            sdk = ALIASES[request.path_params["alias"]]
            body = await request.body()
            assert b"private-fixture-value" not in body and b"src/count.go" in body
            assert b"offline-gateway-test-key" not in body
            assert any("test-upstream-credential" in value for value in request.headers.values())
            calls.append(sdk)
            turn = calls.count(sdk)
            if turn == 2:
                # Successful, metered model run, but no review decision.
                return JSONResponse(answer(sdk, MODELS[sdk], '{"feedback":"unclear"}'))
            if turn == 4:
                # A valid approval fits in raw text but not as a JSON string.
                output = '{"approved":' + "\t" * (128 * 1024) + 'true,"feedback":"ok"}'
                assert len(output.encode()) < 256 * 1024 < len(JSONResponse(output).body)
                return JSONResponse(answer(sdk, MODELS[sdk], output))
            result = answer(sdk, MODELS[sdk])
            if sdk == "openai-agents" and turn in (5, 6):
                # Compatible servers may send complete totals but no breakdown.
                result["usage"]["prompt_tokens_details"] = None
            if turn == 3 or (sdk == "openai-agents" and turn == 6):
                # A valid-looking approval must not survive an HTTP failure.
                result["error"] = {"message": "private-upstream"}
                return JSONResponse(result, status_code=429 if sdk == "openai-agents" else 503)
            return JSONResponse(result)

        service.routes.append(Route("/{alias}/{rest:path}", provider, methods=["POST"]))
        config = uvicorn.Config(service, access_log=False, log_level="error", ws="none")
        server = uvicorn.Server(config)
        worker = asyncio.create_task(server.serve(sockets=[sock]))
        try:
            async with asyncio.timeout(15):
                while not server.started:
                    if worker.done():
                        await worker
                        raise RuntimeError("gateway failed to start")
                    await asyncio.sleep(.03)
            env = dict(os.environ, FORGEPILOT_SDK_TEST_URL=local, GOPROXY="off",
                       FORGEPILOT_SDK_TEST_PINNED="1" if pinned else "0")
            proc = await asyncio.create_subprocess_exec(
                "go", "test", "-tags=sdkloopback", "-count=1", "-v", "-run",
                "^TestSDKGatewayLoopback$", "./internal/pilot", env=env,
                cwd=Path(__file__).resolve().parents[1])
            expected = [sdk for sdk in MODELS for _ in range(4)] + ["openai-agents"] * 2
            if await proc.wait() != 0 or calls != expected:
                raise SystemExit("gateway integration failed")
        finally:
            server.should_exit = True
            await worker


async def main():
    await once(False)
    await once(True)


if __name__ == "__main__":
    asyncio.run(main())
