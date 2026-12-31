"""Real SDK execution with synthetic provider transports. Never connect to cloud APIs."""
import json
import sys
import unittest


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


def answer(sdk, model):
    val='{"approved":true,"feedback":"ok"}'
    if sdk=="openai-agents": data=dict(id="chatcmpl-1",object="chat.completion",created=1000000,model=model,choices=[dict(index=0,message=dict(role="assistant",content=val),finish_reason="stop")],usage=dict(prompt_tokens=43,completion_tokens=10,total_tokens=53,prompt_tokens_details=dict(cached_tokens=2)))
    if sdk=="pydantic-anthropic": data=dict(type="message",id="msg_1",role="assistant",model=model,content=[dict(type="text",text=val)],stop_reason="end_turn",usage=dict(input_tokens=38,output_tokens=10,cache_read_input_tokens=2,cache_creation_input_tokens=3))
    if sdk=="pydantic-google": data=dict(candidates=[dict(index=0,content=dict(role="model",parts=[dict(text=val)]),finishReason="STOP")],usageMetadata=dict(promptTokenCount=43,candidatesTokenCount=8,thoughtsTokenCount=2,cachedContentTokenCount=2,totalTokenCount=53),modelVersion=model)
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

    async def run_wire(self, sdk, raw, expect_unknown=False):
        calls = []

        async def handler(request):
            calls.append(request.method)
            return http.Response(200, content=raw.encode())

        if expect_unknown:
            with self.assertRaises(Exception) as caught:
                await invoke(target(sdk), JOB, http.MockTransport(handler))
            self.assertNotIsInstance(caught.exception, UnsupportedSettings)
            result = None
        else:
            result = await invoke(target(sdk), JOB, http.MockTransport(handler))
        self.assertEqual(calls, ["POST"])
        return result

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

    async def test_duplicate_provider_fields(self):
        fields = {"openai-agents": ["finish_reason", "completion_tokens"],
                  "pydantic-anthropic": ["stop_reason", "output_tokens"],
                  "pydantic-google": ["finishReason", "candidatesTokenCount"]}
        for sdk, names in fields.items():
            for name in names:
                with self.subTest(sdk=sdk, field=name):
                    raw = json.dumps(answer(sdk, MODELS[sdk]))
                    key = json.dumps(name) + ":"
                    await self.run_wire(sdk, raw.replace(key, key + " null, " + key), expect_unknown=True)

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

    async def test_openai_cache_write(self):
        sdk = "openai-agents"
        data = answer(sdk, MODELS[sdk])
        data["usage"]["prompt_tokens_details"]["cache_write_tokens"] = 3
        result = await self.run_wire(sdk, json.dumps(data))
        self.assertEqual(result["usage"], {"input_tokens": 43, "output_tokens": 10,
                                           "cache_read_tokens": 2, "cache_write_tokens": 3})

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
