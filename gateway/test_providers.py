"""Real SDK execution with synthetic provider transports. Never connect to cloud APIs."""
import json
import sys
import unittest
from unittest.mock import patch


def offline(event, args):
    # asyncio on Windows uses a loopback socket pair.
    if event == "socket.connect" and isinstance(args[1], tuple) and args[1][0] not in ("127.0.0.1", "::1"):
        raise RuntimeError("external connection blocked in SDK tests")


sys.addaudithook(offline)

from providers import BASES, Target, UnsupportedSettings, http, invoke

MODELS = {"openai-agents": "gpt-4o-mini", "pydantic-anthropic": "claude-test",
          "pydantic-google": "gemini-test"}
JOB = {"instructions": "Return a JSON review.", "input": '{"title":"fixture counter"}',
       "max_output_tokens": 256}
ALIASES = dict(zip(("oa", "claude", "gemini"), MODELS))


def target(sdk):
    return Target(sdk, MODELS[sdk], BASES[sdk], "test-upstream-credential")


def answer(sdk, model, val='{"approved":true,"feedback":"ok"}'):
    if sdk=="openai-agents": data=dict(id="chatcmpl-1",object="chat.completion",created=1000000,model=model,choices=[dict(index=0,message=dict(role="assistant",content=val),finish_reason="stop")],usage=dict(prompt_tokens=43,completion_tokens=10,total_tokens=53,prompt_tokens_details=dict(cached_tokens=2)))
    if sdk=="pydantic-anthropic": data=dict(type="message",id="msg_1",role="assistant",model=model,content=[dict(type="text",text=val)],stop_reason="end_turn",usage=dict(input_tokens=38,output_tokens=10,cache_read_input_tokens=2,cache_creation_input_tokens=3))
    if sdk=="pydantic-google": data=dict(candidates=[dict(index=0,content=dict(role="model",parts=[dict(text=val)]),finishReason="STOP")],usageMetadata=dict(promptTokenCount=43,candidatesTokenCount=8,thoughtsTokenCount=2,cachedContentTokenCount=2,totalTokenCount=53),modelVersion=model)
    return data


def cache_answer(sdk, read, write, stopped):
    """None omits the counter. Keep normalized input at 43 for every case."""
    data = answer(sdk, MODELS[sdk])
    if sdk == "openai-agents":
        usage = data["usage"]
        del usage["prompt_tokens_details"]
        if read is not None or write is not None:
            usage["prompt_tokens_details"] = {k: v for k, v in (
                ("cached_tokens", read), ("cache_write_tokens", write)) if v is not None}
        if stopped:
            data["choices"][0]["finish_reason"] = "length"
    elif sdk == "pydantic-anthropic":
        data["usage"] = {"input_tokens": 43 - (read or 0) - (write or 0), "output_tokens": 10}
        if read is not None:
            data["usage"]["cache_read_input_tokens"] = read
        if write is not None:
            data["usage"]["cache_creation_input_tokens"] = write
        if stopped:
            data["stop_reason"] = "max_tokens"
    else:
        if read is None:
            del data["usageMetadata"]["cachedContentTokenCount"]
        else:
            data["usageMetadata"]["cachedContentTokenCount"] = read
        if stopped:
            data["candidates"][0]["finishReason"] = "MAX_TOKENS"
    return data


class ProviderTests(unittest.IsolatedAsyncioTestCase):
    async def test_run(self):
        for sdk in MODELS:
            for sampling in ({"temperature": 0}, {"top_p": 0.75}, {}):
                with self.subTest(sdk=sdk, sampling=sampling):
                    calls = []

                    async def handler(request):
                        body = json.loads(request.content)
                        calls.append(body)
                        self.assertTrue(any("test-upstream-credential" in value for value in request.headers.values()))
                        self.assertIn(JOB["instructions"], request.content.decode())
                        self.assertIn("fixture counter", request.content.decode())
                        self.assertFalse(body.get("tools"))
                        self.assertFalse(body.get("stream"))
                        return http.Response(200, json=answer(sdk, MODELS[sdk]))

                    result = await invoke(target(sdk), {**JOB, **sampling}, http.MockTransport(handler))
                    self.assertEqual(len(calls), 1)
                    self.assertEqual(result["status"], "completed")
                    self.assertEqual(json.loads(result["output"]), {"approved": True, "feedback": "ok"})
                    self.assertEqual(result["usage"], {"input_tokens": 43, "output_tokens": 10,
                                                       "cache_read_tokens": 2,
                                                       "cache_write_tokens": 3 if sdk == "pydantic-anthropic" else 0})

    async def test_no_internal_retry(self):
        for sdk in MODELS:
            for status in (307, 429, 503):
                calls = []

                async def handler(request):
                    calls.append(request.url)
                    return http.Response(status, headers={"location": "https://redirect.invalid"})

                with self.subTest(sdk=sdk, status=status):
                    with self.assertRaises(Exception):
                        await invoke(target(sdk), JOB, http.MockTransport(handler))
                    self.assertEqual(len(calls), 1)

    async def run_wire(self, sdk, raw, expect_unknown=False, *, status=200):
        calls = []

        async def handler(request):
            calls.append(request.method)
            return http.Response(status, content=raw.encode())

        if expect_unknown:
            with self.assertRaises(Exception) as caught:
                await invoke(target(sdk), JOB, http.MockTransport(handler))
            self.assertNotIsInstance(caught.exception, UnsupportedSettings)
            result = None
        else:
            result = await invoke(target(sdk), JOB, http.MockTransport(handler))
        self.assertEqual(calls, ["POST"])
        return result

    async def test_http_error_keeps_only_confirmed_usage(self):
        for sdk in MODELS:
            field = "usageMetadata" if sdk == "pydantic-google" else "usage"
            success = answer(sdk, MODELS[sdk], '{"approved":true,"feedback":"private result"}')
            error = {"error": {"message": "private diagnostics"}, "status": "rejected", field: success[field]}
            expected = {"input_tokens": 43, "output_tokens": 10, "cache_read_tokens": 2,
                        "cache_write_tokens": 3 if sdk == "pydantic-anthropic" else 0}
            # Neither a request to retry nor an apparently finished answer
            # authorizes a second dispatch or a verdict on HTTP failure.
            for status, data in ((429, error), (503, success), (401, success | error)):
                with self.subTest(sdk=sdk, status=status):
                    result = await self.run_wire(sdk, json.dumps(data), status=status)
                    self.assertEqual(result, {"status": "unknown", "usage": expected})

    async def test_http_error_preserves_cache_presence_even_on_explicit_stop(self):
        for sdk in MODELS:
            for read in (None, 0):
                with self.subTest(sdk=sdk, read=read):
                    data = cache_answer(sdk, read, None, stopped=True)
                    result = await self.run_wire(sdk, json.dumps(data), status=500)
                    expected = {"input_tokens": 43, "output_tokens": 10}
                    if read is not None:
                        expected.update(cache_read_tokens=0, cache_write_tokens=0)
                    self.assertEqual(result, {"status": "unknown", "usage": expected})

    async def test_http_error_receipt_scope(self):
        for sdk in MODELS:
            data = answer(sdk, MODELS[sdk])
            raw = json.dumps(data)
            for status, body in ((200, json.dumps(data | {"error": {"message": "ambiguous"}})),
                                 (204, raw), (206, raw), (302, raw), (503, ""),
                                 (429, json.dumps({"error": data})), (503, raw[:-1])):
                with self.subTest(sdk=sdk, status=status):
                    await self.run_wire(sdk, body, expect_unknown=True, status=status)
        # Do not discard a conflicting Gemini alias when extracting the
        # canonical usage block from an HTTP error.
        sdk = "pydantic-google"
        data = answer(sdk, MODELS[sdk])
        data["usage_metadata"] = {"total_token_count": 999}
        await self.run_wire(sdk, json.dumps(data), expect_unknown=True, status=503)

    async def test_unconfirmed_wire_usage(self):
        cases = {
            "openai-agents": [("completion_tokens", None), ("completion_tokens", True),
                              ("prompt_tokens", 43.0), ("total_tokens", 54), ("total_tokens", None),
                              ("prompt_tokens_details", {"cached_tokens": True})],
            "pydantic-anthropic": [("output_tokens", None), ("input_tokens", "38"),
                                   ("cache_read_input_tokens", True), ("cache_creation_input_tokens", -1),
                                   ("cache_creation", {"ephemeral_5m_input_tokens": 5})],
            "pydantic-google": [("candidatesTokenCount", None), ("thoughtsTokenCount", None),
                                ("totalTokenCount", None), ("totalTokenCount", 52), ("toolUsePromptTokenCount", 2),
                                ("cachedContentTokenCount", True), ("candidates_token_count", 1)],
        }
        for sdk, mutations in cases.items():
            for key, value in mutations:
                with self.subTest(sdk=sdk, key=key, value=value):
                    data = answer(sdk, MODELS[sdk])
                    usage = data.get("usage", data.get("usageMetadata"))
                    if value is None:
                        del usage[key]
                    else:
                        usage[key] = value
                    await self.run_wire(sdk, json.dumps(data), expect_unknown=True)
                    await self.run_wire(sdk, json.dumps(data), expect_unknown=True, status=503)

    async def test_duplicate_provider_fields(self):
        fields = {"openai-agents": ["finish_reason", "completion_tokens"],
                  "pydantic-anthropic": ["stop_reason", "output_tokens"],
                  "pydantic-google": ["finishReason", "candidatesTokenCount"]}
        for sdk, names in fields.items():
            for name in names:
                with self.subTest(sdk=sdk, field=name):
                    raw = json.dumps(answer(sdk, MODELS[sdk]))
                    key = json.dumps(name) + ":"
                    duplicate = raw.replace(key, key + " null, " + key)
                    await self.run_wire(sdk, duplicate, expect_unknown=True)
                    await self.run_wire(sdk, duplicate, expect_unknown=True, status=429)

    async def test_empty_terminal_failures_preserve_usage(self):
        for sdk in MODELS:
            for refused in (True, False):
                with self.subTest(sdk=sdk, refused=refused):
                    data = answer(sdk, MODELS[sdk])
                    if sdk == "openai-agents":
                        data["choices"][0].update(message={"role": "assistant", "content": ""},
                                                  finish_reason="content_filter" if refused else "length")
                    elif sdk == "pydantic-anthropic":
                        data.update(content=[], stop_reason="refusal" if refused else "max_tokens")
                    elif refused:
                        data.update(candidates=[], promptFeedback={"blockReason": "SAFETY"})
                    else:
                        data["candidates"][0].update(content={"role": "model", "parts": []},
                                                     finishReason="MAX_TOKENS")
                    result = await self.run_wire(sdk, json.dumps(data))
                    self.assertEqual(result, {"status": "failed", "usage": {
                        "input_tokens": 43, "output_tokens": 10, "cache_read_tokens": 2,
                        "cache_write_tokens": 3 if sdk == "pydantic-anthropic" else 0}})

    async def test_openai_nullable_cache_details(self):
        sdk = "openai-agents"
        for details, split in (
            (None, None),
            ({"cached_tokens": None, "cache_write_tokens": None}, None),
            ({"cached_tokens": 0, "cache_write_tokens": None}, (0, 0)),
            ({"cached_tokens": None, "cache_write_tokens": 3}, (0, 3)),
            ({"cached_tokens": 2, "cache_write_tokens": None}, (2, 0)),
        ):
            for status in (200, 429):
                with self.subTest(details=details, status=status):
                    data = answer(sdk, MODELS[sdk])
                    data["usage"]["prompt_tokens_details"] = details
                    expected = {"input_tokens": 43, "output_tokens": 10}
                    if split is not None:
                        expected.update(cache_read_tokens=split[0], cache_write_tokens=split[1])
                    if status != 200:
                        data["error"] = {"message": "private upstream error"}
                    result = await self.run_wire(sdk, json.dumps(data), status=status)
                    if status == 200:
                        self.assertEqual(result["status"], "completed")
                        self.assertEqual(result["usage"], expected)
                    else:
                        self.assertEqual(result, {"status": "unknown", "usage": expected})

        for details in (False, 0, [], "", {"cached_tokens": "0"}, {"cache_write_tokens": False},
                        {"cache_write_tokens": 44}, {"cached_tokens": -1, "cache_write_tokens": None}):
            for status in (200, 503):
                with self.subTest(details=details, status=status):
                    data = answer(sdk, MODELS[sdk])
                    data["usage"]["prompt_tokens_details"] = details
                    await self.run_wire(sdk, json.dumps(data), expect_unknown=True, status=status)

    async def check_cache_result(self, sdk, data, split, status, stopped):
        expected = {"input_tokens": 43, "output_tokens": 10}
        if split is not None:
            expected.update(cache_read_tokens=split[0], cache_write_tokens=split[1])
        result = await self.run_wire(sdk, json.dumps(data), status=status)
        if status != 200:
            self.assertEqual(result, {"status": "unknown", "usage": expected})
        elif stopped:
            self.assertEqual(result, {"status": "failed", "usage": expected})
        else:
            self.assertEqual(result["status"], "completed")
            self.assertEqual(result["usage"], expected)
            self.assertEqual(json.loads(result["output"]), {"approved": True, "feedback": "ok"})

    async def test_nullable_native_cache_counters(self):
        cases = {
            "pydantic-anthropic": [(None, None), (0, None), (None, 0), (2, None), (None, 3), (43, None)],
            "pydantic-google": [(None, None), (0, None), (2, None)],
        }
        for sdk, pairs in cases.items():
            for read, write in pairs:
                for status, stopped in ((200, False), (200, True), (503, False)):
                    with self.subTest(sdk=sdk, read=read, write=write, status=status, stopped=stopped):
                        data = cache_answer(sdk, read, write, stopped)
                        if sdk == "pydantic-anthropic":
                            data["usage"].update(cache_read_input_tokens=read, cache_creation_input_tokens=write)
                        else:
                            data["usageMetadata"]["cachedContentTokenCount"] = read
                        split = None if read is None and write is None else (read or 0, write or 0)
                        await self.check_cache_result(sdk, data, split, status, stopped)

    async def test_native_required_counts_stay_strict(self):
        cases = {
            "pydantic-anthropic": {"input_tokens": None, "output_tokens": None, "cache_read_input_tokens": "0",
                                   "cache_creation_input_tokens": False, "cache_creation": {"ephemeral_5m_input_tokens": None}},
            "pydantic-google": {"promptTokenCount": None, "candidatesTokenCount": None, "totalTokenCount": None,
                                "cachedContentTokenCount": "0"},
        }
        for sdk, changes in cases.items():
            for key, value in changes.items():
                with self.subTest(sdk=sdk, key=key):
                    data = cache_answer(sdk, None, None, stopped=False)
                    data.get("usage", data.get("usageMetadata"))[key] = value
                    for status in (200, 503):
                        await self.run_wire(sdk, json.dumps(data), expect_unknown=True, status=status)

    async def test_deepseek_cache_receipts(self):
        sdk = "openai-agents"
        hit, miss, details = "prompt_cache_hit_tokens", "prompt_cache_miss_tokens", "prompt_tokens_details"
        # The OpenAI SDK can supply a default zero for a missing nested
        # counter. A verified top-level hit still counts exactly once.
        for fields, split in (
            ({hit: 18, miss: 25}, (18, 0)),
            ({hit: 0, miss: 43}, (0, 0)),
            ({hit: 43}, (43, 0)),
            ({hit: None, miss: None}, None),
            ({hit: 18, details: {"cached_tokens": 18}}, (18, 0)),
            ({miss: 25, details: {"cached_tokens": 18}}, (18, 0)),
            ({hit: 18, miss: 25, details: {"cached_tokens": None, "cache_write_tokens": 3}}, (18, 3)),
        ):
            for status, stopped in ((200, False), (200, True), (429, False)):
                with self.subTest(fields=fields, status=status, stopped=stopped):
                    data = cache_answer(sdk, None, None, stopped)
                    data["usage"].update(fields)
                    await self.check_cache_result(sdk, data, split, status, stopped)

    async def test_deepseek_rejects_unconfirmed_cache(self):
        sdk = "openai-agents"
        hit, miss, details = "prompt_cache_hit_tokens", "prompt_cache_miss_tokens", "prompt_tokens_details"
        for fields in (
            {miss: 25}, {hit: 18, miss: 26}, {hit: 18, details: {"cached_tokens": 0}},
            {hit: 0, details: {"cached_tokens": 18}}, {hit: 42, details: {"cache_write_tokens": 2}},
            {hit: 18, details: {"cached_tokens": 17}}, {hit: 18, miss: 25, "total_tokens": None},
            {hit: True}, {hit: -1}, {hit: "18"}, {hit: 44}, {hit: 18, miss: 25.0}, {hit: 43, miss: False},
        ):
            with self.subTest(fields=fields):
                data = cache_answer(sdk, None, None, stopped=False)
                data["usage"].update(fields)
                for status in (200, 429):
                    await self.run_wire(sdk, json.dumps(data), expect_unknown=True, status=status)

    async def test_openai_cache_write(self):
        sdk = "openai-agents"
        data = answer(sdk, MODELS[sdk])
        data["usage"]["prompt_tokens_details"]["cache_write_tokens"] = 3
        result = await self.run_wire(sdk, json.dumps(data))
        self.assertEqual(result["usage"], {"input_tokens": 43, "output_tokens": 10,
                                           "cache_read_tokens": 2, "cache_write_tokens": 3})

    async def test_cache_split_presence_on_completion_and_stop(self):
        for sdk in MODELS:
            cases = [(None, None), (0, None)]
            if sdk != "pydantic-google":
                cases += [(None, 0), (None, 3), (0, 0)]
            for read, write in cases:
                for stopped in (False, True):
                    with self.subTest(sdk=sdk, read=read, write=write, stopped=stopped):
                        data = cache_answer(sdk, read, write, stopped)
                        result = await self.run_wire(sdk, json.dumps(data))
                        expected = {"input_tokens": 43, "output_tokens": 10}
                        if read is not None or write is not None:
                            expected.update(cache_read_tokens=read or 0, cache_write_tokens=write or 0)
                        self.assertEqual(result["usage"], expected)
                        self.assertEqual(result["status"], "failed" if stopped else "completed")

    async def test_absent_cache_cannot_confirm_nonzero_sdk_counts(self):
        # Simulate an SDK that inferred cache hits missing from the raw receipt.
        with patch("providers.wire_usage", return_value={"input_tokens": 43, "output_tokens": 10}):
            for sdk in MODELS:
                with self.subTest(sdk=sdk), self.assertRaisesRegex(ValueError, "unconfirmed usage"):
                    await self.run_wire(sdk, json.dumps(answer(sdk, MODELS[sdk])))

    async def test_metered_failure_after_sdk_result_preserves_cache_presence(self):
        sdk = "openai-agents"
        for details in ({}, {"cached_tokens": 0}):
            with self.subTest(details=details):
                data = answer(sdk, MODELS[sdk])
                data["usage"].update(completion_tokens=0, total_tokens=43, prompt_tokens_details=details)
                result = await self.run_wire(sdk, json.dumps(data))
                expected = {"input_tokens": 43, "output_tokens": 0}
                if details:
                    expected.update(cache_read_tokens=0, cache_write_tokens=0)
                self.assertEqual(result, {"status": "failed", "usage": expected})

    async def test_continuation_is_terminal(self):
        sdk = "pydantic-google"
        data = answer(sdk, MODELS[sdk])
        data["candidates"][0]["finishReason"] = "CONTINUATION"
        data["continuationToken"] = "do-not-resume"
        result = await self.run_wire(sdk, json.dumps(data))
        self.assertEqual(result["status"], "failed")
        self.assertEqual(result["usage"]["output_tokens"], 10)

    async def test_explicit_zero_is_confirmed(self):
        sdk = "openai-agents"
        data = answer(sdk, MODELS[sdk])
        data["choices"][0]["finish_reason"] = "length"
        data["usage"].update(completion_tokens=0, total_tokens=43)
        result = await self.run_wire(sdk, json.dumps(data))
        self.assertEqual(result["status"], "failed")
        self.assertEqual(result["usage"]["output_tokens"], 0)
        unknown = await self.run_wire(sdk, json.dumps(data), status=503)
        self.assertEqual(unknown, {"status": "unknown", "usage": result["usage"]})

    async def test_partial_is_not_success(self):
        for sdk in MODELS:
            data = answer(sdk, MODELS[sdk])
            if sdk == "openai-agents":
                data["choices"][0]["finish_reason"] = "length"
            elif sdk == "pydantic-anthropic":
                data["stop_reason"] = "max_tokens"
            else:
                data["candidates"][0]["finishReason"] = "MAX_TOKENS"
            with self.subTest(sdk=sdk):
                result = await invoke(target(sdk), JOB, http.MockTransport(lambda req: http.Response(200, json=data)))
                self.assertEqual(result["status"], "failed")
                self.assertNotIn("output", result)
                self.assertEqual(result["usage"]["output_tokens"], 10)


if __name__ == "__main__":
    unittest.main()
