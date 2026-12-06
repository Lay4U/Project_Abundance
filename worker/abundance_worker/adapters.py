# SPDX-License-Identifier: Apache-2.0
"""Adapters turn one question into one answer.

`none` is the deterministic cost-0 baseline and the only adapter that runs by
default. `ollama` (local model, loopback host only) and `openai-compatible`
(paid API) are opt-in. The Go side refuses to enable them without consent; the
worker re-checks the paid rule as a second guard.

Timeouts are never retried. A paid call whose outcome is unknown is settled as
unknown, not retried and not refunded.
"""

from __future__ import annotations

import json
import socket
import urllib.error
import urllib.request
from typing import Any
from urllib.parse import urlsplit

from abundance_worker.budget import Budget

LOOPBACK_HOSTS = frozenset({"127.0.0.1", "localhost", "::1"})
MICROS_PER_MTOK = 1_000_000
# Tokens a chat template may add around one user message (role markers, separators).
CHAT_TEMPLATE_OVERHEAD_TOKENS = 32


class AdapterError(RuntimeError):
    code = "PROVIDER_ERROR"


class AdapterTimeout(AdapterError):
    code = "TIMEOUT"


# Closed set of failure causes a run can report in its run metadata. Every run has exactly one.
FAILURE_CAUSES = ("none", "timeout", "budget_exceeded", "provider_error", "outbound_blocked")

_CAUSE_BY_CODE = {
    None: "none",
    "TIMEOUT": "timeout",
    "BUDGET_EXCEEDED": "budget_exceeded",
    "PROVIDER_ERROR": "provider_error",
    "OUTBOUND_BLOCKED": "outbound_blocked",
}


def identity_contract(adapter: Any) -> dict[str, Any]:
    """Fields of the hashed result that name the executor's model and its declared limits.

    They are reproducible: a verifier that runs the same deterministic adapter
    writes the same values. Nothing observed at run time belongs here.
    """
    return {
        "model_id": adapter.model_id,
        "provider": adapter.provider,
        "limits": {"max_output_tokens": adapter.max_output_tokens},
    }


def run_metadata(
    adapter: Any,
    *,
    timeout_s: float,
    budget_micros: int,
    failure_code: str | None,
    spent_micros_this_run: int,
    unknown_micros_this_run: int,
    reserved_micros_open: int,
) -> dict[str, Any]:
    """Run-environment facts for the unsigned local run metadata. Never hashed.

    observed_cost_micros is an integer only when every cost of the run is known.
    Any unknown or still-open reservation makes it null: an unknown cost is
    never written as 0. A run with no paid call has a known cost of 0.
    provider_version is null because no adapter queries a provider version.
    """
    known = unknown_micros_this_run == 0 and reserved_micros_open == 0
    return {
        "provider_version": None,
        "timeout_s": timeout_s,
        "limits": {"budget_micros": budget_micros},
        "observed_cost_micros": spent_micros_this_run if known else None,
        "failure_cause": _CAUSE_BY_CODE[failure_code],
        "cost": {
            "spent_micros_this_run": spent_micros_this_run,
            "unknown_micros_this_run": unknown_micros_this_run,
            "reserved_micros_open": reserved_micros_open,
        },
    }


def prompt_for(question: str) -> str:
    return f"Answer with a short answer only.\nQuestion: {question}\nAnswer:"


def _is_loopback(host: str | None) -> bool:
    return host in LOOPBACK_HOSTS


# No implicit proxies: urllib would otherwise pick up proxy settings from the
# environment or, on Windows, the registry, and send the API key through a proxy
# the participant never configured. Proxies must be an explicit future setting.
class _RefuseRedirects(urllib.request.HTTPRedirectHandler):
    """Never follow a redirect.

    urllib would re-send the request, Authorization header included, to whatever
    host and scheme the Location names, and the loopback and https checks made on
    the configured URL would not apply to it.
    """

    def redirect_request(self, req, fp, code, msg, headers, newurl):  # noqa: D102
        raise urllib.error.HTTPError(req.full_url, code, "redirect refused", headers, fp)


_OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), _RefuseRedirects())


def _post_json(url: str, body: dict[str, Any], headers: dict[str, str], timeout_s: float) -> dict[str, Any]:
    data = json.dumps(body).encode("utf-8")
    request = urllib.request.Request(url, data=data, method="POST")
    request.add_header("Content-Type", "application/json")
    for name, value in headers.items():
        request.add_header(name, value)
    try:
        with _OPENER.open(request, timeout=timeout_s) as response:
            payload = response.read()
    except urllib.error.HTTPError as exc:
        raise AdapterError(f"HTTP {exc.code}") from exc
    except (TimeoutError, socket.timeout) as exc:
        raise AdapterTimeout("request timed out") from exc
    except urllib.error.URLError as exc:
        if isinstance(exc.reason, (TimeoutError, socket.timeout)):
            raise AdapterTimeout("request timed out") from exc
        raise AdapterError("connection failed") from exc
    try:
        decoded = json.loads(payload.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise AdapterError("response is not JSON") from exc
    if not isinstance(decoded, dict):
        raise AdapterError("response is not a JSON object")
    return decoded


class NoneAdapter:
    """Deterministic baseline: answers with the last word of the question. No model, no network, cost 0."""

    name = "none"
    provider = "builtin"
    model_id = "none"
    max_output_tokens = None

    def predict(self, item: dict[str, str], budget: Budget) -> str:
        words = item["question"].rstrip("?.!").split()
        return words[-1] if words else ""


class OllamaAdapter:
    """A local Ollama server. Loopback only, so no prompt leaves the machine. Cost 0 by definition here."""

    name = "ollama"
    provider = "ollama"

    def __init__(self, base_url: str, model: str, timeout_s: float, max_output_tokens: int) -> None:
        parts = urlsplit(base_url)
        if parts.scheme != "http" or not _is_loopback(parts.hostname):
            raise ValueError("the ollama adapter accepts only http://127.0.0.1 or localhost URLs")
        self.base_url = base_url.rstrip("/")
        self.model = model
        self.model_id = model
        self.timeout_s = timeout_s
        self.max_output_tokens = max_output_tokens

    def predict(self, item: dict[str, str], budget: Budget) -> str:
        body = {
            "model": self.model,
            "prompt": prompt_for(item["question"]),
            "stream": False,
            "options": {"num_predict": self.max_output_tokens},
        }
        response = _post_json(f"{self.base_url}/api/generate", body, {}, self.timeout_s)
        text = response.get("response")
        if not isinstance(text, str):
            raise AdapterError("ollama response has no text")
        return text.strip()


class OpenAICompatibleAdapter:
    """A paid chat-completions API. Every call reserves budget first and settles after.

    Prices are integer micro-USD per million tokens. The API key is passed in
    by the caller (read from the environment by the CLI) and is never logged,
    written to a result, or sent anywhere but the Authorization header.
    """

    name = "openai-compatible"
    provider = "openai-compatible"

    def __init__(
        self,
        base_url: str,
        model: str,
        api_key: str,
        price_in_micros_per_mtok: int,
        price_out_micros_per_mtok: int,
        max_output_tokens: int,
        timeout_s: float,
    ) -> None:
        parts = urlsplit(base_url)
        if not (parts.scheme == "https" or (parts.scheme == "http" and _is_loopback(parts.hostname))):
            raise ValueError("the openai-compatible adapter requires https (http only for loopback)")
        if not api_key:
            raise ValueError("the openai-compatible adapter needs an API key")
        if price_in_micros_per_mtok < 0 or price_out_micros_per_mtok < 0:
            raise ValueError("prices must not be negative")
        self.base_url = base_url.rstrip("/")
        self.model = model
        self.model_id = model
        self._api_key = api_key
        self.price_in = price_in_micros_per_mtok
        self.price_out = price_out_micros_per_mtok
        self.max_output_tokens = max_output_tokens
        self.timeout_s = timeout_s

    def reservation_micros(self, prompt_text: str) -> int:
        # Worst case: one token per UTF-8 byte of the prompt (a byte-level tokenizer
        # never needs more), plus the chat-template overhead, plus the full output cap.
        # Counting characters would undercount prompts full of multi-byte characters.
        worst_in = len(prompt_text.encode("utf-8")) + CHAT_TEMPLATE_OVERHEAD_TOKENS
        return _ceil_micros(worst_in * self.price_in + self.max_output_tokens * self.price_out)

    def predict(self, item: dict[str, str], budget: Budget) -> str:
        prompt_text = prompt_for(item["question"])
        reservation = budget.reserve(self.reservation_micros(prompt_text))
        body = {
            "model": self.model,
            "messages": [{"role": "user", "content": prompt_text}],
            "max_tokens": self.max_output_tokens,
            "temperature": 0,
        }
        try:
            response = _post_json(
                f"{self.base_url}/chat/completions",
                body,
                {"Authorization": f"Bearer {self._api_key}"},
                self.timeout_s,
            )
        except AdapterError:
            # Sent, then failed or timed out: the spend may or may not have happened.
            budget.settle(reservation, None)
            raise
        actual = self._actual_micros(response)
        budget.settle(reservation, actual)
        if actual is None:
            return ""  # no usage data: the cost stays unknown and the answer is not trusted
        return _first_choice_text(response)

    def _actual_micros(self, response: dict[str, Any]) -> int | None:
        usage = response.get("usage")
        if not isinstance(usage, dict):
            return None
        tokens_in = usage.get("prompt_tokens")
        tokens_out = usage.get("completion_tokens")
        if not isinstance(tokens_in, int) or not isinstance(tokens_out, int):
            return None
        if tokens_in < 0 or tokens_out < 0:
            return None
        return _ceil_micros(tokens_in * self.price_in + tokens_out * self.price_out)


def _ceil_micros(numerator: int) -> int:
    return (numerator + MICROS_PER_MTOK - 1) // MICROS_PER_MTOK


def _first_choice_text(response: dict[str, Any]) -> str:
    choices = response.get("choices")
    if not isinstance(choices, list) or not choices or not isinstance(choices[0], dict):
        raise AdapterError("response has no choices")
    message = choices[0].get("message")
    if not isinstance(message, dict) or not isinstance(message.get("content"), str):
        raise AdapterError("response has no message text")
    return message["content"].strip()
