# SPDX-License-Identifier: Apache-2.0
"""The hashed result carries identity and declared limits only. Run facts go to the run metadata.

All providers here are loopback fakes. No test sends a request to a real provider.
"""

import json
from pathlib import Path

from abundance_worker import cli
from abundance_worker.adapters import FAILURE_CAUSES
from tests.fake_server import FakeProvider

REPO = Path(__file__).resolve().parents[2]
FIXTURE = REPO / "campaigns" / "first-benchmark" / "fixture" / "qa.jsonl"

# Fields an independent verifier must reproduce: they live in the hashed result.
HASHED_CONTRACT_KEYS = {"model_id", "provider", "limits"}
# Run-environment facts: they live only in the unsigned run metadata, never in the hashed result.
RUN_FACT_KEYS = {"timeout_s", "observed_cost_micros", "failure_cause", "provider_version", "cost"}


def _run(tmp_path, config):
    """Run one job. Returns (hashed result, run metadata)."""
    path = tmp_path / "config.json"
    path.write_text(json.dumps(config), encoding="utf-8")
    out = tmp_path / "result.json"
    meta = tmp_path / "meta.json"
    code = cli.main(
        ["run", "--dataset", str(FIXTURE), "--config", str(path), "--out", str(out), "--meta", str(meta)]
    )
    assert code == 0
    return json.loads(out.read_text(encoding="utf-8")), json.loads(meta.read_text(encoding="utf-8"))


def _openai_config(base_url, budget_micros, timeout_s=5.0):
    return {
        "adapter": "openai-compatible",
        "allow_paid": True,
        "budget_micros": budget_micros,
        "timeout_s": timeout_s,
        "openai": {
            "base_url": base_url,
            "model": "fake-model",
            "api_key_env": "ABUNDANCE_CONTRACT_TEST_KEY",
            "price_in_micros_per_mtok": 1_000_000,
            "price_out_micros_per_mtok": 1_000_000,
            "max_output_tokens": 8,
        },
    }


def test_none_result_hashes_identity_and_meta_holds_a_known_zero_cost(tmp_path):
    doc, meta = _run(tmp_path, {"adapter": "none", "budget_micros": 0})
    assert HASHED_CONTRACT_KEYS <= doc.keys()
    assert doc["schema"] == "abundance-worker-result/2"
    assert doc["model_id"] == "none"
    assert doc["provider"] == "builtin"
    assert doc["limits"] == {"max_output_tokens": None}
    assert RUN_FACT_KEYS.isdisjoint(doc.keys())
    assert meta["schema"] == "abundance-worker-run-metadata/1"
    assert meta["timeout_s"] == cli.DEFAULT_TIMEOUT_S
    assert meta["provider_version"] is None
    # A run with no paid call has a known cost of 0, which is not the same as unknown.
    assert meta["observed_cost_micros"] == 0
    assert meta["failure_cause"] == "none"


def test_paid_success_records_the_observed_cost_as_an_integer_in_meta(tmp_path, monkeypatch):
    monkeypatch.setenv("ABUNDANCE_CONTRACT_TEST_KEY", "contract-test-key-not-real-0001")

    def respond(body):
        return 200, {
            "choices": [{"message": {"content": "answer"}}],
            "usage": {"prompt_tokens": 1, "completion_tokens": 1},
        }

    with FakeProvider(respond) as fake:
        doc, meta = _run(tmp_path, _openai_config(fake.base_url, budget_micros=10_000_000))
    assert doc["status"] == "succeeded"
    assert doc["model_id"] == "fake-model"
    assert doc["provider"] == "openai-compatible"
    assert doc["limits"]["max_output_tokens"] == 8
    assert RUN_FACT_KEYS.isdisjoint(doc.keys())
    assert isinstance(meta["observed_cost_micros"], int)
    assert meta["observed_cost_micros"] == meta["cost"]["spent_micros_this_run"] > 0
    assert meta["cost"]["unknown_micros_this_run"] == 0
    assert meta["limits"]["budget_micros"] == 10_000_000


def test_timeout_makes_the_observed_cost_null_and_names_the_cause(tmp_path, monkeypatch):
    monkeypatch.setenv("ABUNDANCE_CONTRACT_TEST_KEY", "contract-test-key-not-real-0002")

    def respond(body):
        return 200, {"choices": [{"message": {"content": "late"}}]}

    with FakeProvider(respond, delay_s=1.0) as fake:
        doc, meta = _run(tmp_path, _openai_config(fake.base_url, budget_micros=10_000_000, timeout_s=0.2))
    assert doc["status"] == "failed"
    assert doc["failure_code"] == "TIMEOUT"
    assert meta["failure_cause"] == "timeout"
    # The reservation was sent and its outcome is unknown: the cost is null, never 0.
    assert meta["cost"]["unknown_micros_this_run"] > 0
    assert meta["observed_cost_micros"] is None


def test_budget_refusal_is_a_budget_exceeded_cause(tmp_path, monkeypatch):
    monkeypatch.setenv("ABUNDANCE_CONTRACT_TEST_KEY", "contract-test-key-not-real-0003")

    def respond(body):
        return 200, {
            "choices": [{"message": {"content": "answer"}}],
            "usage": {"prompt_tokens": 1, "completion_tokens": 1},
        }

    with FakeProvider(respond) as fake:
        doc, meta = _run(tmp_path, _openai_config(fake.base_url, budget_micros=120))
    assert doc["failure_code"] == "BUDGET_EXCEEDED"
    assert meta["failure_cause"] == "budget_exceeded"
    assert meta["observed_cost_micros"] == meta["cost"]["spent_micros_this_run"]


def test_ollama_result_names_its_model_and_provider(tmp_path):
    def respond(body):
        return 200, {"response": "answer"}

    with FakeProvider(respond) as fake:
        doc, meta = _run(
            tmp_path,
            {
                "adapter": "ollama",
                "budget_micros": 0,
                "ollama": {"base_url": fake.base_url, "model": "tiny-local", "max_output_tokens": 16},
            },
        )
    assert doc["model_id"] == "tiny-local"
    assert doc["provider"] == "ollama"
    assert doc["limits"]["max_output_tokens"] == 16
    assert meta["observed_cost_micros"] == 0
    assert meta["failure_cause"] == "none"


def test_outbound_block_is_reported_as_its_own_cause(tmp_path):
    class Leaky(cli.NoneAdapter):
        def predict(self, item, budget):
            return "ops@example.org"

    original = cli.NoneAdapter
    cli.NoneAdapter = Leaky
    try:
        doc, meta = _run(tmp_path, {"adapter": "none", "budget_micros": 0})
    finally:
        cli.NoneAdapter = original
    assert doc["failure_code"] == "OUTBOUND_BLOCKED"
    assert meta["failure_cause"] == "outbound_blocked"
    assert meta["failure_cause"] in FAILURE_CAUSES
    assert meta["observed_cost_micros"] == 0


def test_two_none_runs_hash_identically_even_with_different_timeouts(tmp_path):
    # The hashed bytes do not depend on the run-environment timeout.
    first = tmp_path / "a"
    second = tmp_path / "b"
    first.mkdir()
    second.mkdir()
    doc_a, _ = _run(first, {"adapter": "none", "budget_micros": 0, "timeout_s": 5})
    doc_b, _ = _run(second, {"adapter": "none", "budget_micros": 0, "timeout_s": 500})
    assert doc_a == doc_b
