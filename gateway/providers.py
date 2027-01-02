"""SDK adapters for isolated, single-turn jobs. No tools, memory or handoffs."""
import json
import logging
import os
from dataclasses import dataclass, field

# Do not export prompts, results or provider URLs to a tracing backend.
os.environ["PYDANTIC_AI_NO_BANNER"] = "1"
os.environ["PYDANTIC_AI_NO_VERSION_CHECK"] = "1"
os.environ["OPENAI_AGENTS_DISABLE_TRACING"] = "1"
os.environ["OPENAI_AGENTS_DONT_LOG_MODEL_DATA"] = "1"
os.environ["OPENAI_AGENTS_DONT_LOG_TOOL_DATA"] = "1"
for name in ("openai", "anthropic", "httpx2", "httpcore", "openai.agents", "google_genai", "pydantic_ai"):
    logging.getLogger(name).setLevel(logging.CRITICAL + 1)

import httpx2 as http
from agents import Agent as OpenAIAgent, ModelSettings, OpenAIChatCompletionsModel, Runner, RunConfig, set_tracing_disabled
from anthropic import AsyncAnthropic
from google.genai.types import HttpRetryOptions
from openai import AsyncOpenAI
from pydantic_ai import Agent
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.google import GoogleModel
from pydantic_ai.providers.anthropic import AnthropicProvider
from pydantic_ai.providers.google import GoogleProvider
from pydantic_ai.usage import UsageLimits

set_tracing_disabled(True)

BASES = {
    "openai-agents": "https://api.openai.com/v1",
    "pydantic-anthropic": "https://api.anthropic.com",
    "pydantic-google": "https://generativelanguage.googleapis.com",
}


@dataclass(frozen=True)
class Target:
    sdk: str
    model: str
    base_url: str
    key: str = field(repr=False)
    max_output_tokens: int | None = None


def unique(pairs):
    data = {}
    for key, value in pairs:
        if key in data:
            raise ValueError("duplicate field")
        data[key] = value
    return data


def count(obj, key, default=None):
    if not isinstance(obj, dict):
        raise ValueError("invalid usage object")
    value = obj.get(key, default)
    if type(value) is not int or not 0 <= value <= 2**63 - 1:
        raise ValueError("invalid token count")
    return value


def cache_count(obj, key):
    """Optional cache counters may be null. An actual zero is still a report."""
    if isinstance(obj, dict) and obj.get(key) is None:
        return None
    return count(obj, key)


def wire_usage(sdk, body, *, error_response=False):
    """Reject coercions and missing totals before the SDK can replace them with zero."""
    if not isinstance(body, dict) or ("error" in body and not error_response):
        raise ValueError("invalid provider response")
    if sdk == "openai-agents":
        u = body["usage"]
        prompt = count(u, "prompt_tokens")
        output = count(u, "completion_tokens")
        # The Chat Completions SDK permits null for the details object
        # and for either cache counter. A numeric zero still reports a split.
        details = u.get("prompt_tokens_details")
        if details is None:
            details = {}
        if not isinstance(details, dict):
            raise ValueError("invalid prompt token details")
        read = cache_count(details, "cached_tokens")
        write = cache_count(details, "cache_write_tokens")
        # DeepSeek-compatible servers can also report the same reads
        # at the top level. Misses are not billable cache writes.
        hit = cache_count(u, "prompt_cache_hit_tokens")
        miss = cache_count(u, "prompt_cache_miss_tokens")
        if hit is not None:
            if read is not None and hit != read:
                raise ValueError("conflicting cache reads")
            read = hit
        if miss is not None and (read is None or read + miss != prompt):
            raise ValueError("inconsistent cache misses")
        if count(u, "total_tokens") != prompt + output:
            raise ValueError("inconsistent token total")
    elif sdk == "pydantic-anthropic":
        u = body["usage"]
        read = cache_count(u, "cache_read_input_tokens")
        write = cache_count(u, "cache_creation_input_tokens")
        prompt = count(u, "input_tokens") + (read or 0) + (write or 0)
        output = count(u, "output_tokens")
        split = u.get("cache_creation")
        if split is not None and (write or 0) != (count(split, "ephemeral_5m_input_tokens", 0)
                                                   + count(split, "ephemeral_1h_input_tokens", 0)):
            raise ValueError("inconsistent cache writes")
    elif sdk == "pydantic-google":
        u = body["usageMetadata"]
        # The Python client can also accept snake_case aliases. Only the
        # canonical API fields may contribute to this receipt.
        if ("usage_metadata" in body or any(k in u for k in (
                "prompt_token_count", "candidates_token_count", "cached_content_token_count",
                "total_token_count", "thoughts_token_count", "tool_use_prompt_token_count"))):
            raise ValueError("ambiguous token counters")
        prompt = count(u, "promptTokenCount")
        output = count(u, "candidatesTokenCount") + count(u, "thoughtsTokenCount", 0)
        read, write = cache_count(u, "cachedContentTokenCount"), None
        if count(u, "toolUsePromptTokenCount", 0) or count(u, "totalTokenCount") != prompt + output:
            raise ValueError("inconsistent token total")
    else:
        raise ValueError("unsupported SDK")
    if prompt < 1 or (read or 0) + (write or 0) > prompt or max(prompt, output) > 2**63 - 1:
        raise ValueError("inconsistent token counters")
    receipt = {"input_tokens": prompt, "output_tokens": output}
    if read is not None or write is not None:
        receipt.update(cache_read_tokens=read or 0, cache_write_tokens=write or 0)
    return receipt


def terminal_failure(sdk, body):
    """Recognize explicit provider stops even if the SDK rejects an empty result."""
    if sdk == "openai-agents":
        choices = body.get("choices", [])
        return len(choices) == 1 and choices[0].get("finish_reason") in ("length", "content_filter")
    if sdk == "pydantic-anthropic":
        return body.get("stop_reason") in ("max_tokens", "refusal", "model_context_window_exceeded")
    choices = body.get("candidates", [])
    if not choices:
        return body.get("promptFeedback", {}).get("blockReason") in (
            "SAFETY", "BLOCKLIST", "PROHIBITED_CONTENT", "IMAGE_SAFETY")
    return len(choices) == 1 and choices[0].get("finishReason") in (
        "MAX_TOKENS", "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "CONTINUATION")


class UnsupportedSettings(ValueError):
    """The SDK omitted a requested control before any request was sent."""


class OneCall(http.AsyncBaseTransport):
    """Enforce the one-call budget below the SDK, including any internal retries."""

    def __init__(self, target, job, inner):
        self.target = target
        self.job = job
        self.unsupported = False
        self.inner = inner
        self.sent = False
        self.complete = False
        self.receipt = None
        self.failed = False
        self.error_usage = None

    async def aclose(self):
        await self.inner.aclose()

    async def handle_async_request(self, request):
        base = http.URL(self.target.base_url)
        url = request.url
        if (self.sent or request.method != "POST" or
                (url.scheme, url.host, url.port) != (base.scheme, base.host, base.port)):
            raise ValueError("unexpected SDK request")
        # Some SDK/model combinations silently discard sampling options.
        # Verify the serialized request before any billable work.
        body = json.loads(request.content)
        settings = body.get("generationConfig", body)
        cap = settings.get("maxOutputTokens", settings.get("max_completion_tokens", settings.get("max_tokens")))
        if (cap != self.job["max_output_tokens"] or body.get("tools") or body.get("stream") or
                "temperature" in self.job and settings.get("temperature") != self.job["temperature"] or
                "top_p" in self.job and settings.get("topP", settings.get("top_p")) != self.job["top_p"]):
            self.unsupported = True
            raise UnsupportedSettings()
        self.sent = True
        response = await self.inner.handle_async_request(request)
        try:
            buf = bytearray()
            async for chunk in response.aiter_bytes():
                if len(buf) + len(chunk) > 4 * 1024 * 1024:
                    raise ValueError("response too large")
                buf.extend(chunk)
            # Never honor an upstream redirect, including SDK-level redirects.
            if 400 <= response.status_code < 600:
                # Only the canonical top-level meter can survive an HTTP
                # error. Do not give the SDK a message, verdict or redirect.
                result = json.loads(buf.decode("utf-8"), object_pairs_hook=unique)
                self.error_usage = wire_usage(self.target.sdk, result, error_response=True)
                raise ValueError("provider returned no confirmed result")
            if response.status_code != 200:
                raise ValueError("provider returned no confirmed result")
            result = json.loads(buf.decode("utf-8"), object_pairs_hook=unique)
            self.receipt = wire_usage(self.target.sdk, result)
            self.failed = terminal_failure(self.target.sdk, result)
            if self.failed:
                # Do not let the SDK request a continuation or discard the
                # receipt when the provider intentionally returned no text.
                raise ValueError("provider stopped generation")
            self.complete = self.finished(result)
            if self.target.sdk == "openai-agents":
                usage = result["usage"]
                details = usage.get("prompt_tokens_details") or {}
                if usage.get("prompt_cache_hit_tokens") is not None and details.get("cached_tokens") is None:
                    # The SDK only counts the nested representation. Supply
                    # the validated alias so the usual four-way check runs.
                    usage["prompt_tokens_details"] = {**details, "cached_tokens": self.receipt["cache_read_tokens"]}
                    return http.Response(200, json=result)
            return http.Response(200, content=bytes(buf), headers={"content-type": "application/json"})
        finally:
            await response.aclose()

    def finished(self, body):
        if not isinstance(body, dict) or "error" in body:
            return False
        if self.target.sdk == "openai-agents":
            choices = body.get("choices", [])
            if len(choices) != 1 or choices[0].get("finish_reason") != "stop":
                return False
            msg = choices[0].get("message", {})
            return not any(msg.get(key) for key in ("tool_calls", "function_call", "refusal"))
        if self.target.sdk == "pydantic-anthropic":
            return (body.get("stop_reason") == "end_turn"
                    and all(part.get("type") in ("text", "thinking", "redacted_thinking")
                            for part in body.get("content", [])))
        choices = body.get("candidates", [])
        return (len(choices) == 1 and choices[0].get("finishReason") == "STOP"
                and all("text" in part for part in choices[0].get("content", {}).get("parts", [])))


async def invoke(target, job, transport=None):
    guard = OneCall(target, job, transport or http.AsyncHTTPTransport(retries=0, trust_env=False))
    try:
        return await _run(target, job, guard)
    except Exception:
        if guard.error_usage is not None:
            return {"status": "unknown", "usage": guard.error_usage}
        if guard.failed:
            return {"status": "failed", "usage": guard.receipt}
        if guard.unsupported and not guard.sent:
            raise UnsupportedSettings() from None
        raise


async def _run(target, job, guard):
    async with http.AsyncClient(transport=guard, trust_env=False, follow_redirects=False, timeout=175) as client:
        params = {k: job[k] for k in ("temperature", "top_p") if k in job}
        params["max_tokens"] = job["max_output_tokens"]
        if target.sdk == "openai-agents":
            api = AsyncOpenAI(api_key=target.key, base_url=target.base_url, max_retries=0, http_client=client)
            model = OpenAIChatCompletionsModel(target.model, api)
            role = OpenAIAgent(name="ForgePilot", instructions=job["instructions"], model=model,
                               model_settings=ModelSettings(**params, store=False))
            result = await Runner.run(role, job["input"], max_turns=1, run_config=RunConfig(tracing_disabled=True))
            u = result.context_wrapper.usage
            output = result.final_output
            read = u.input_tokens_details.cached_tokens or 0
            write = u.input_tokens_details.cache_write_tokens or 0
        else:
            if target.sdk == "pydantic-anthropic":
                api = AsyncAnthropic(api_key=target.key, base_url=target.base_url, max_retries=0, http_client=client,
                                     default_headers={"anthropic-version": "2023-06-01"})
                model = AnthropicModel(target.model, provider=AnthropicProvider(anthropic_client=api))
            elif target.sdk == "pydantic-google":
                api = GoogleProvider(api_key=target.key, base_url=target.base_url, http_client=client,
                                     retry_options=HttpRetryOptions(attempts=1))
                model = GoogleModel(target.model, provider=api)
            else:
                raise ValueError("unsupported SDK")
            role = Agent(model, instructions=job["instructions"], retries=0)
            result = await role.run(job["input"], model_settings=params,
                                    usage_limits=UsageLimits(request_limit=1, tool_calls_limit=0))
            u = result.usage
            output = result.output
            read, write = u.cache_read_tokens, u.cache_write_tokens
        if u.requests != 1 or not guard.sent:
            raise ValueError("unconfirmed request count")
        usage = {"input_tokens": u.input_tokens, "output_tokens": u.output_tokens,
                 "cache_read_tokens": read, "cache_write_tokens": write}
        # SDKs fill absent counters with zeros. Compare all four counts
        # but keep the provider's distinction between absent and zero.
        if (guard.receipt is None or any(type(n) is not int or n < 0 for n in usage.values()) or
                usage != {"cache_read_tokens": 0, "cache_write_tokens": 0, **guard.receipt}):
            raise ValueError("unconfirmed usage")
        if (not guard.complete or u.output_tokens < 1 or not isinstance(output, str)
                or not output.strip() or len(output.encode()) > 1024 * 1024):
            return {"status": "failed", "usage": guard.receipt}
        return {"status": "completed", "output": output, "usage": guard.receipt}
