"""Offline contract tests for the SDK gateway using an in-process ASGI client."""
import asyncio
import json
import unittest
from dataclasses import replace
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import httpx2 as http

from providers import BASES, Target, UnsupportedSettings
from server import MAX_BODY, app_for, load, main


TOKEN = "synthetic-gateway-token"
KEY = "synthetic-provider-key"
AUTH = {"Authorization": "Bearer " + TOKEN}
SPEC = {"sdk": "openai-agents", "model": "test/model:1", "credential": "upstream"}
JOB = {"model": "writer", "instructions": "生成测试", "input": "example", "max_output_tokens": 32}
USAGE = {"input_tokens": 8, "output_tokens": 2, "cache_read_tokens": 0, "cache_write_tokens": 0}
ANSWER = {"status": "completed", "output": "done", "usage": USAGE}


class GatewayConfigTests(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.config = self.root / "agents.json"
        self.secrets = self.root / "secrets"
        self.secrets.mkdir()
        (self.secrets / "gateway").write_text(TOKEN + "\n", encoding="ascii")
        (self.secrets / "upstream").write_text(KEY + "\n", encoding="ascii")

    def read(self, mappings):
        raw = mappings if isinstance(mappings, str) else json.dumps(mappings)
        self.config.write_text(raw, encoding="utf8")
        return load(self.config, self.secrets)

    def test_aliases_resolve_at_startup(self):
        base = "https://example.invalid:8443/api"
        specs = {name: dict(SPEC, sdk=name) for name in BASES}
        specs["writer.v1"] = dict(SPEC, base_url=base + "///")
        token, targets = self.read(specs)
        self.assertEqual(token, TOKEN)
        self.assertEqual(set(targets), set(specs))
        for alias, target in targets.items():
            sdk = specs[alias]["sdk"]
            expected = base if alias == "writer.v1" else BASES[sdk]
            self.assertEqual(target, Target(sdk, SPEC["model"], expected, KEY))
            self.assertNotIn(KEY, repr(target))

    def test_alias_output_limit_is_optional_and_does_not_change_identity(self):
        pinned = dict(SPEC, pin=True)
        _, original = self.read({"writer": pinned})
        alias = next(iter(original))
        self.assertIsNone(original[alias].max_output_tokens)
        for limit in (1, 65536):
            _, targets = self.read({"writer": dict(pinned, max_output_tokens=limit)})
            self.assertEqual(targets[alias].max_output_tokens, limit)
        for limit in (None, True, False, 0, -1, 65537, 1.0, "32", [], {}):
            with self.subTest(limit=limit), self.assertRaises(ValueError):
                self.read({"writer": dict(SPEC, max_output_tokens=limit)})

    def test_binding_identity_and_rotation(self):
        spec = dict(SPEC, pin=True)
        first = next(iter(self.read({"writer": spec})[1]))
        self.assertRegex(first, r"^writer@[a-f0-9]{64}$")
        self.assertNotIn(KEY, first)
        self.assertNotIn(TOKEN, first)
        for alias, change in (("writer2", {}), ("writer", {"model": "other"}),
                              ("writer", {"base_url": "https://other.invalid"}),
                              ("writer", {"sdk": "pydantic-anthropic"})):
            with self.subTest(alias=alias, field=list(change)):
                self.assertNotIn(first, self.read({alias: spec | change})[1])
        (self.secrets / "upstream").write_text(KEY + "-rotated", encoding="ascii")
        (self.secrets / "gateway").write_text(TOKEN + "-rotated", encoding="ascii")
        self.assertIn(first, self.read({"writer": spec | {"base_url": BASES[SPEC["sdk"]] + "/"}})[1])
        self.assertEqual(list(self.read({"writer": SPEC | {"pin": False}})[1]), ["writer"])
        for pin in ("true", 1, {}, None):
            with self.subTest(pin=pin), self.assertRaises(ValueError):
                self.read({"writer": SPEC | {"pin": pin}})
        with self.assertRaises(ValueError):
            self.read({first: SPEC})

    def test_resolve_bound_id_offline(self):
        alias = "w" * 64
        _, targets = self.read({alias: SPEC | {"pin": True}, "stable": SPEC})
        resolved = next(iter(targets))
        self.assertEqual(len(resolved), 129)
        with patch("server.uvicorn.run") as run, patch("builtins.print") as out:
            main(["--resolve", alias], self.config, self.secrets)
            out.assert_called_once_with(resolved)
            main(["--resolve", "stable"], self.config, self.secrets)
            out.assert_called_with("stable")
            main(["--check", resolved, "stable"], self.config, self.secrets)
            with self.assertRaisesRegex(SystemExit, "position 1$"):
                main(["--check", alias], self.config, self.secrets)
            for args in (["--resolve", KEY], ["--resolve", alias, "extra"], ["--resolve"]):
                with self.subTest(args=args), self.assertRaises(SystemExit) as ctx:
                    main(args, self.config, self.secrets)
                self.assertNotIn(KEY, str(ctx.exception))
            run.assert_not_called()

    def test_check_config_offline(self):
        self.read({"writer": SPEC, "audit": dict(SPEC, model="test2")})
        with patch("server.uvicorn.run") as run, patch("builtins.print") as out:
            main(["--check", "writer", "audit"], self.config, self.secrets)
            out.assert_called_once_with("SDK gateway configuration OK (2 aliases, 2 checked). No model called.")
            main(["--check"], self.config, self.secrets)
            with self.assertRaisesRegex(SystemExit, "position 2, 3$"):
                main(["--check", "writer", KEY, "missing"], self.config, self.secrets)
            with self.assertRaisesRegex(SystemExit, "Usage"):
                main(["--chek"], self.config, self.secrets)
            (self.secrets / "gateway").unlink()
            for args in (["--check"], []):
                with self.assertRaisesRegex(SystemExit, "^Check SDK gateway aliases, model IDs, URLs and credential files.$"):
                    main(args, self.config, self.secrets)
            run.assert_not_called()

    def test_example_requires_real_model_ids(self):
        for value in ("REPLACE_OPENAI_MODEL_ID", "REPLACE_CLAUDE_MODEL_ID", "REPLACE_GEMINI_MODEL_ID"):
            with self.subTest(model=value), self.assertRaisesRegex(ValueError, "replace example model ID"):
                self.read({"writer": dict(SPEC, model=value)})

    def test_invalid_and_duplicate_mappings(self):
        raw = json.dumps(SPEC)
        invalid = (
            None, [], {}, {str(i): SPEC for i in range(65)}, {"bad name": SPEC},
            {"a" * 65: SPEC}, {"writer": []}, {"writer": dict(SPEC, extra=True)},
            {"writer": dict(SPEC, sdk="other")}, {"writer": dict(SPEC, model="bad name")},
            {"writer": dict(SPEC, credential="../key")}, {"writer": dict(SPEC, credential="gateway")},
            '{"writer":' + raw + ',"writer":' + raw + '}',
            '{"writer":' + raw[:-1] + ',"model":"other"}}',
        )
        for i, mapping in enumerate(invalid):
            with self.subTest(case=i), self.assertRaises(ValueError):
                self.read(mapping)

    def test_upstream_base_requires_clean_https_url(self):
        for base in ("http://example.invalid", "https:///path", "https://user@example.invalid",
                     "https://example.invalid:0", "https://example.invalid:65536",
                     "https://example.invalid/?q=1", "https://example.invalid/#tag",
                     "https://example.invalid/a b", "https://example.invalid/a\\b"):
            with self.subTest(base=base), self.assertRaises(ValueError):
                self.read({"writer": dict(SPEC, base_url=base)})

    def test_credentials_must_exist_be_valid_and_differ(self):
        for name, original in (("gateway", TOKEN), ("upstream", KEY)):
            path = self.secrets / name
            path.unlink()
            with self.assertRaises(FileNotFoundError):
                self.read({"writer": SPEC})
            for i, value in enumerate(("", "x" * 15, "x" * 4097, "a b" * 12, "é" * 20)):
                path.write_text(value, encoding="utf8")
                with self.subTest(name=name, case=i), self.assertRaises(ValueError):
                    self.read({"writer": SPEC})
            path.write_text(original, encoding="ascii")
        (self.secrets / "upstream").write_text(TOKEN, encoding="ascii")
        with self.assertRaises(ValueError):
            self.read({"writer": SPEC})


class GatewayEndpointTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.run_job = AsyncMock(return_value=ANSWER)
        self.targets = {
            "writer": Target(SPEC["sdk"], SPEC["model"], "https://example.invalid", KEY),
            "audit": Target("pydantic-anthropic", "review", "https://review.invalid", KEY),
        }
        app = app_for(TOKEN, self.targets, run=self.run_job, concurrency=1)
        self.client = await self.enterAsyncContext(http.AsyncClient(
            transport=http.ASGITransport(app=app), base_url="http://test.local", trust_env=False))

    def check(self, response, code, body=None):
        self.assertEqual(response.status_code, code)
        self.assertEqual(response.headers["cache-control"], "no-store")
        self.assertEqual(response.json(), body if body is not None else {"status": "rejected"})

    async def submit(self, **kwargs):
        return await self.client.post("/runs", headers=AUTH, **(kwargs or {"json": JOB}))

    async def test_health_aliases_and_methods(self):
        self.check(await self.client.get("/healthz"), 200, {"ready": True})
        self.check(await self.client.get("/models", headers=AUTH), 200,
                   {"data": [{"id": "audit"}, {"id": "writer"}]})
        self.assertEqual((await self.client.get("/runs", headers=AUTH)).status_code, 405)
        self.assertEqual((await self.client.post("/runs/", headers=AUTH, json=JOB)).status_code, 404)
        self.run_job.assert_not_awaited()

    async def test_alias_output_limit_is_local_and_never_clamps_a_job(self):
        self.targets["writer"] = replace(self.targets["writer"], max_output_tokens=32)
        self.check(await self.client.get("/models", headers=AUTH), 200,
                   {"data": [{"id": "audit"}, {"id": "writer", "max_output_tokens": 32}]})
        self.check(await self.submit(json=dict(JOB, max_output_tokens=33)), 422)
        self.run_job.assert_not_awaited()
        for model, limit in (("writer", 1), ("writer", 32), ("audit", 65536)):
            job = dict(JOB, model=model, max_output_tokens=limit)
            self.check(await self.submit(json=job), 200, ANSWER)
            self.run_job.assert_awaited_once_with(self.targets[model], job)
            self.run_job.reset_mock()

    async def test_only_one_authorization_header_and_no_query(self):
        duplicate = list(AUTH.items()) * 2
        for method, path in (("GET", "/models"), ("POST", "/runs")):
            for i, (headers, query) in enumerate((
                    ({}, ""), ({"Authorization": "Bearer " + KEY}, ""),
                    ({"Authorization": TOKEN}, ""), (duplicate, ""), (AUTH, "?extra=1"))):
                with self.subTest(path=path, case=i):
                    response = await self.client.request(method, path + query, headers=headers, json=JOB)
                    self.check(response, 401)
        self.run_job.assert_not_awaited()

    async def test_binding_must_match_even_while_busy(self):
        pinned = "writer@" + "c" * 64
        stale = "writer@" + "a" * 64
        target = replace(self.targets["writer"], max_output_tokens=32)
        app = app_for(TOKEN, {pinned: target}, run=self.run_job, concurrency=1)
        started = asyncio.Event()
        wait = asyncio.Event()

        async def hold(*args):
            started.set()
            await wait.wait()
            return ANSWER

        self.run_job.side_effect = hold
        async with asyncio.timeout(5), http.AsyncClient(
                transport=http.ASGITransport(app=app), base_url="http://test.local", trust_env=False) as client:
            catalog = await client.get("/models", headers=AUTH)
            self.check(catalog, 200, {"data": [{"id": pinned, "max_output_tokens": 32}]})

            async def submit(model, limit=32):
                return await client.post("/runs", headers=AUTH, json=dict(JOB, model=model, max_output_tokens=limit))

            for invalid in ("writer@", "writer@" + "A" * 64, "writer@" + "c" * 65, pinned + "@"):
                self.check(await submit(invalid), 400)
            self.check(await submit(stale), 412)
            self.check(await submit("writer"), 412)
            self.run_job.assert_not_awaited()
            first = asyncio.create_task(submit(pinned))
            try:
                await started.wait()
                self.check(await submit(stale), 412)
                self.check(await submit("writer"), 412)
                self.check(await submit(pinned, 33), 422)
                self.check(await submit(pinned), 429)
            finally:
                wait.set()
                self.check(await first, 200, ANSWER)
            self.run_job.assert_awaited_once_with(target, JOB | {"model": pinned})
        # Removing a pinned mapping or reverting to a floating one must not
        # let a previously selected deployment fall back to the bare name.
        self.check(await self.submit(json=JOB | {"model": pinned}), 412)
        self.run_job.assert_awaited_once()

    async def test_valid_job_is_forwarded_once_and_usage_is_preserved(self):
        for settings in ({"temperature": 0, "max_output_tokens": 1},
                         {"model": "audit", "top_p": 1.0, "max_output_tokens": 65536}):
            data = JOB | settings
            self.check(await self.submit(json=data), 200, ANSWER)
            self.run_job.assert_awaited_once_with(self.targets[data["model"]], data)
            self.run_job.reset_mock()
        failed = {"status": "failed", "usage": USAGE}
        self.run_job.return_value = failed
        self.check(await self.submit(), 200, failed)
        self.run_job.assert_awaited_once()

    async def test_encoded_response_limit_retains_only_verified_usage(self):
        # Measure the envelope, including UTF-8, escaped output and counters.
        # Keep the wire limit independent of the implementation under test.
        limit = 256 * 1024
        prefix = '私有"\n\\' * 20000
        for usage in (USAGE, {"input_tokens": 43, "output_tokens": 10, "cache_read_tokens": 2},
                      {"input_tokens": 43, "output_tokens": 10}):
            with self.subTest(usage=usage):
                self.run_job.reset_mock()
                body = ANSWER | {"usage": usage, "output": prefix}
                encoded = json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode()
                self.assertLess(len(encoded), limit)
                body["output"] += "x" * (limit - len(encoded))
                self.run_job.return_value = body
                exact = await self.submit()
                self.check(exact, 200, body)
                self.assertEqual(len(exact.content), limit)
                self.run_job.assert_awaited_once()
                self.run_job.reset_mock()

                over = body["output"] + "x"
                self.assertLess(len(over.encode()), limit)
                self.run_job.return_value = body | {"output": over}
                response = await self.submit()
                self.assertLess(len(response.content), 512)
                self.check(response, 200, {"status": "failed", "usage": usage})
                self.run_job.assert_awaited_once()

    async def test_unknown_with_usage_remains_a_gateway_error(self):
        for usage, extra in ((USAGE, {}), ({"input_tokens": 43, "output_tokens": 0},
                                           {"output": "private result", "error": KEY})):
            with self.subTest(usage=usage):
                receipt = {"status": "unknown", "usage": usage}
                self.run_job.return_value = receipt | extra
                self.check(await self.submit(), 502, receipt)
                self.run_job.assert_awaited_once_with(self.targets["writer"], JOB)
                self.run_job.reset_mock()

    async def test_job_shape_types_and_bounds(self):
        invalid = [[], "text", {"model": "writer"}]
        invalid.extend({k: v for k, v in JOB.items() if k != missing} for missing in JOB)
        invalid.extend([dict(JOB, model="unmapped"), dict(JOB, model="bad name"),
                        dict(JOB, tools=[]), dict(JOB, temperature=0, top_p=0)])
        for field in ("model", "instructions", "input"):
            invalid.extend(JOB | {field: value} for value in (None, 2, "", "  \n"))
        for field in ("temperature", "top_p"):
            invalid.extend(JOB | {field: value} for value in (None, True, "1", -0.1, 1.01))
        invalid.extend(dict(JOB, max_output_tokens=v) for v in (True, 1.0, "1", 0, -1, 65537))
        for i, data in enumerate(invalid):
            with self.subTest(case=i):
                self.check(await self.submit(json=data), 400)
        self.run_job.assert_not_awaited()

    async def test_bad_encoding_and_duplicate_job_fields(self):
        raw = json.dumps(JOB).encode()[:-1]
        for body in (b"{", b"\xff", raw + b',"model":"audit"}',
                     raw + b',"in\\u0070ut":"second"}', raw + b',"top_p":NaN}',
                     json.dumps(dict(JOB, input="\ud800")).encode()):
            with self.subTest(body=body):
                self.check(await self.submit(content=body), 400)
        self.run_job.assert_not_awaited()

    async def test_body_limit_across_chunks_releases_capacity(self):
        body = json.dumps(JOB).encode().ljust(MAX_BODY)

        async def oversized():
            yield body
            yield b" "

        self.check(await self.submit(content=oversized()), 413)
        self.run_job.assert_not_awaited()
        self.check(await self.submit(content=body), 200, ANSWER)
        self.run_job.assert_awaited_once_with(self.targets["writer"], JOB)

    async def test_concurrent_call_rejected_and_slot_released_on_cancel(self):
        started = asyncio.Event()
        release = asyncio.Event()

        async def hold(*args):
            started.set()
            await release.wait()
            return ANSWER

        self.run_job.side_effect = hold
        async with asyncio.timeout(5):
            first = asyncio.create_task(self.submit())
            try:
                await started.wait()
                self.check(await self.submit(), 429)
                self.check(await self.client.post("/runs", json=JOB), 401)
                self.check(await self.client.get("/healthz"), 200, {"ready": True})
                self.run_job.assert_awaited_once()
            finally:
                first.cancel()
                release.set()
                with self.assertRaises(asyncio.CancelledError):
                    await first
            self.check(await self.submit(), 200, ANSWER)
            self.assertEqual(self.run_job.await_count, 2)

    async def test_preflight_rejection_and_uncertain_outcomes(self):
        for error, status in ((UnsupportedSettings(KEY), 400), (ValueError(KEY), 502),
                              (TimeoutError(KEY), 502), (RuntimeError(KEY), 502)):
            with self.subTest(error=type(error).__name__):
                self.run_job.side_effect = error
                self.check(await self.submit(), status, {"status": "unknown"} if status == 502 else None)
                self.run_job.assert_awaited_once()
                self.run_job.reset_mock()
        self.run_job.side_effect = None
        # Even a serialization failure occurs after the injected SDK ran.
        self.run_job.return_value = {"status": "completed", "output": object()}
        self.check(await self.submit(), 502, {"status": "unknown"})
        self.run_job.assert_awaited_once()
        self.run_job.return_value = ANSWER
        self.check(await self.submit(), 200, ANSWER)

    async def test_timeout_before_and_after_dispatch(self):
        # Expire one real asyncio deadline on the next turn, without sleeping
        # for 15 or 180 seconds or affecting the transport's own event loop.
        async def stream():
            await asyncio.sleep(0)
            yield json.dumps(JOB).encode()

        async def run(*args):
            await asyncio.sleep(0)
            return ANSWER

        self.run_job.side_effect = run
        for limit, code, result, calls in ((15, 400, "rejected", 0), (180, 502, "unknown", 1)):
            def deadline(seconds):
                return asyncio.timeout(0 if seconds == limit else None)

            with self.subTest(limit=limit), patch("server.asyncio", SimpleNamespace(timeout=deadline)):
                self.check(await self.submit(content=stream()), code, {"status": result})
                self.assertEqual(self.run_job.await_count, calls)
        self.check(await self.submit(), 200, ANSWER)
        self.assertEqual(self.run_job.await_count, 2)


if __name__ == "__main__":
    unittest.main()
