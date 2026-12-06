# SPDX-License-Identifier: Apache-2.0
import pytest

from abundance_worker.adapters import (
    AdapterError,
    AdapterTimeout,
    NoneAdapter,
    OllamaAdapter,
    OpenAICompatibleAdapter,
)
from abundance_worker.budget import Budget, BudgetExceeded
from tests.fake_server import FakeProvider

ITEM = {"id": "q1", "question": "What is the capital city of France?", "answer": "Paris"}


def test_none_adapter_is_deterministic_and_uses_no_network():
    budget = Budget(0)
    adapter = NoneAdapter()
    assert adapter.predict(ITEM, budget) == "France"
    assert adapter.predict(ITEM, budget) == "France"
    assert budget.spent_micros == 0


def test_ollama_refuses_non_loopback_hosts():
    with pytest.raises(ValueError):
        OllamaAdapter("http://10.0.0.5:11434", "m", 5.0, 16)
    with pytest.raises(ValueError):
        OllamaAdapter("https://127.0.0.1:11434", "m", 5.0, 16)


def test_ollama_talks_to_a_loopback_fake_and_costs_nothing():
    def respond(body):
        assert body["stream"] is False
        assert body["options"]["num_predict"] == 16
        return 200, {"response": " Paris \n"}

    with FakeProvider(respond) as fake:
        adapter = OllamaAdapter(fake.base_url, "tiny", 5.0, 16)
        budget = Budget(0)
        assert adapter.predict(ITEM, budget) == "Paris"
        assert fake.requests[0]["path"] == "/api/generate"
    assert budget.spent_micros == 0


def test_ollama_timeout_is_reported_and_not_retried():
    def respond(body):
        return 200, {"response": "late"}

    with FakeProvider(respond, delay_s=1.0) as fake:
        adapter = OllamaAdapter(fake.base_url, "tiny", 0.2, 16)
        with pytest.raises(AdapterTimeout):
            adapter.predict(ITEM, Budget(0))
        assert len(fake.requests) == 1


def test_openai_refuses_plain_http_to_a_remote_host():
    with pytest.raises(ValueError):
        OpenAICompatibleAdapter("http://example.com/v1", "m", "k", 1, 1, 8, 5.0)


def _openai(base_url: str, budget_timeout: float = 5.0) -> OpenAICompatibleAdapter:
    return OpenAICompatibleAdapter(
        base_url,
        "fake-model",
        "test-key-not-real-0000",
        price_in_micros_per_mtok=1_000_000,  # $1 per Mtok in
        price_out_micros_per_mtok=2_000_000,  # $2 per Mtok out
        max_output_tokens=8,
        timeout_s=budget_timeout,
    )


def test_openai_reserves_before_the_call_and_settles_from_usage():
    def respond(body):
        return 200, {
            "choices": [{"message": {"content": "Paris"}}],
            "usage": {"prompt_tokens": 10, "completion_tokens": 2},
        }

    with FakeProvider(respond) as fake:
        budget = Budget(limit_micros=1_000_000)
        assert _openai(fake.base_url).predict(ITEM, budget) == "Paris"
        assert fake.headers[0]["Authorization"] == "Bearer test-key-not-real-0000"
        assert fake.requests[0]["body"]["max_tokens"] == 8
    # Prices are micro-USD per million tokens: 10 in at 1 micro/token + 2 out at 2 micro/token.
    assert budget.spent_micros == 14
    assert budget.reserved_micros == 0
    assert budget.unknown_micros == 0


def test_openai_refuses_before_sending_when_budget_is_too_small():
    with FakeProvider(lambda body: (200, {})) as fake:
        budget = Budget(limit_micros=1)
        with pytest.raises(BudgetExceeded):
            _openai(fake.base_url).predict(ITEM, budget)
        assert fake.requests == []
    assert budget.spent_micros == 0


def test_openai_timeout_keeps_reservation_as_unknown_and_never_retries():
    def respond(body):
        return 200, {"choices": [{"message": {"content": "late"}}]}

    with FakeProvider(respond, delay_s=1.0) as fake:
        budget = Budget(limit_micros=1_000_000)
        with pytest.raises(AdapterTimeout):
            _openai(fake.base_url, budget_timeout=0.2).predict(ITEM, budget)
        assert len(fake.requests) == 1
    assert budget.unknown_micros > 0
    assert budget.spent_micros == budget.unknown_micros
    assert budget.reserved_micros == 0


def test_openai_missing_usage_settles_as_unknown_and_returns_no_answer():
    def respond(body):
        return 200, {"choices": [{"message": {"content": "Paris"}}]}

    with FakeProvider(respond) as fake:
        budget = Budget(limit_micros=1_000_000)
        assert _openai(fake.base_url).predict(ITEM, budget) == ""
    assert budget.unknown_micros > 0


def test_openai_http_error_is_a_provider_error():
    with FakeProvider(lambda body: (500, {"error": "boom"})) as fake:
        budget = Budget(limit_micros=1_000_000)
        with pytest.raises(AdapterError) as info:
            _openai(fake.base_url).predict(ITEM, budget)
        assert info.value.code == "PROVIDER_ERROR"


def test_system_proxy_settings_are_never_used_implicitly(monkeypatch):
    # A proxy the participant never configured must not see requests (or API keys).
    for name in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY"):
        monkeypatch.setenv(name, "http://127.0.0.1:9")  # discard port: unusable if consulted
    monkeypatch.delenv("NO_PROXY", raising=False)
    monkeypatch.delenv("no_proxy", raising=False)

    with FakeProvider(lambda body: (200, {"response": "ok"})) as fake:
        adapter = OllamaAdapter(fake.base_url, "tiny", 5.0, 16)
        assert adapter.predict(ITEM, Budget(0)) == "ok"
        assert len(fake.requests) == 1


def test_redirects_are_refused_and_the_key_never_follows():
    with FakeProvider(lambda body: (200, {"choices": [{"message": {"content": "x"}}]})) as elsewhere:
        target = elsewhere.base_url + "/chat/completions"
        with FakeProvider(lambda body: (302, {"__location__": target})) as fake:
            budget = Budget(limit_micros=1_000_000)
            with pytest.raises(AdapterError):
                _openai(fake.base_url).predict(ITEM, budget)
            assert len(fake.requests) == 1
        assert elsewhere.requests == []  # neither the request nor the Authorization header moved
    # The call was sent, so its cost is unknown, not refunded.
    assert budget.reserved_micros == 0
    assert budget.unknown_micros > 0


def test_reservation_counts_utf8_bytes_not_characters():
    adapter = _openai("http://127.0.0.1:9")
    ascii_prompt = "a" * 100
    multibyte_prompt = "é" * 100  # 100 characters, 200 UTF-8 bytes
    assert adapter.reservation_micros(multibyte_prompt) > adapter.reservation_micros(ascii_prompt)
    # $1/Mtok in: 200 bytes + 32 template tokens; $2/Mtok out: 8 tokens. Ceil to micros.
    assert adapter.reservation_micros(multibyte_prompt) == (232 * 1_000_000 + 8 * 2_000_000 + 999_999) // 1_000_000
