# SPDX-License-Identifier: Apache-2.0
"""Every worker result records the same contract fields, whatever the adapter.

All providers here are loopback fakes. No test sends a request to a real provider.
"""

import json
from pathlib import Path

from abundance_worker import cli
from abundance_worker.adapters import FAILURE_CAUSES, OUTPUT_SCHEMA_VERSION
from tests.fake_server import FakeProvider

REPO = Path(__file__).resolve().parents[2]
FIXTURE = REPO / "campaigns" / "first-benchmark" / "fixture" / "qa.jsonl"

CONTRACT_KEYS = {
    "model_id",
    "provider",
    "provider_version",
    "timeout_s",
    "limits",
    "observed_cost_micros",
    "output_schema_version",
    "failure_cause",
}


def _run(tmp_path, config):
    path = tmp_path / "config.json"
    path.write_text(json.dumps(config), encoding="utf-8")
    out = tmp_path / "result.json"
    assert cli.main(["run", "--dataset", str(FIXTURE), "--config", str(path), "--out", str(out)]) == 0
    return json.loads(out.read_text(encoding="utf-8"))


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


def test_none_result_has_every_contract_field_and_a_known_zero_cost(tmp_path):
    doc = _run(tmp_path, {"adapter": "none", "budget_micros": 0})
    assert CONTRACT_KEYS <= doc.keys()
    assert doc["model_id"] == "none"
    assert doc["provider"] == "builtin"
    assert doc["provider_version"] is None
    assert doc["timeout_s"] == cli.DEFAULT_TIMEOUT_S
    assert doc["limits"] == {"budget_micros": 0, "max_output_tokens": None}
    # A run with no paid call has a known cost of 0, which is not the same as unknown.
    assert doc["observed_cost_micros"] == 0
    assert doc["output_schema_version"] == OUTPUT_SCHEMA_VERSION == 1
    assert doc["failure_cause"] == "none"


def test_paid_success_records_the_observed_cost_as_an_integer(tmp_path, monkeypatch):
    monkeypatch.setenv("ABUNDANCE_CONTRACT_TEST_KEY", "contract-test-key-not-real-0001")

    def respond(body):
        return 200, {
            "choices": [{"message": {"content": "answer"}}],
            "usage": {"prompt_tokens": 1, "completion_tokens": 1},
        }

    with FakeProvider(respond) as fake:
        doc = _run(tmp_path, _openai_config(fake.base_url, budget_micros=10_000_000))
    assert doc["status"] == "succeeded"
    assert doc["model_id"] == "fake-model"
    assert doc["provider"] == "openai-compatible"
    assert doc["limits"]["max_output_tokens"] == 8
    assert doc["limits"]["budget_micros"] == 10_000_000
    assert isinstance(doc["observed_cost_micros"], int)
    assert doc["observed_cost_micros"] == doc["cost"]["spent_micros_this_run"] > 0
    assert doc["cost"]["unknown_micros_this_run"] == 0


def test_timeout_makes_the_observed_cost_null_and_names_the_cause(tmp_path, monkeypatch):
    monkeypatch.setenv("ABUNDANCE_CONTRACT_TEST_KEY", "contract-test-key-not-real-0002")

    def respond(body):
        return 200, {"choices": [{"message": {"content": "late"}}]}

    with FakeProvider(respond, delay_s=1.0) as fake:
        doc = _run(tmp_path, _openai_config(fake.base_url, budget_micros=10_000_000, timeout_s=0.2))
    assert doc["status"] == "failed"
    assert doc["failure_code"] == "TIMEOUT"
    assert doc["failure_cause"] == "timeout"
    # The reservation was sent and its outcome is unknown: the cost is null, never 0.
    assert doc["cost"]["unknown_micros_this_run"] > 0
    assert doc["observed_cost_micros"] is None


def test_budget_refusal_is_a_budget_exceeded_cause(tmp_path, monkeypatch):
    monkeypatch.setenv("ABUNDANCE_CONTRACT_TEST_KEY", "contract-test-key-not-real-0003")

    def respond(body):
        return 200, {
            "choices": [{"message": {"content": "answer"}}],
            "usage": {"prompt_tokens": 1, "completion_tokens": 1},
        }

    with FakeProvider(respond) as fake:
        doc = _run(tmp_path, _openai_config(fake.base_url, budget_micros=120))
    assert doc["failure_code"] == "BUDGET_EXCEEDED"
    assert doc["failure_cause"] == "budget_exceeded"
    assert doc["observed_cost_micros"] == doc["cost"]["spent_micros_this_run"]


def test_ollama_result_names_its_model_and_provider(tmp_path):
    def respond(body):
        return 200, {"response": "answer"}

    with FakeProvider(respond) as fake:
        doc = _run(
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
    assert doc["observed_cost_micros"] == 0
    assert doc["failure_cause"] == "none"


def test_outbound_block_is_reported_as_its_own_cause(tmp_path):
    class Leaky(cli.NoneAdapter):
        def predict(self, item, budget):
            return "ops@example.org"

    original = cli.NoneAdapter
    cli.NoneAdapter = Leaky
    try:
        doc = _run(tmp_path, {"adapter": "none", "budget_micros": 0})
    finally:
        cli.NoneAdapter = original
    assert doc["failure_code"] == "OUTBOUND_BLOCKED"
    assert doc["failure_cause"] == "outbound_blocked"
    assert doc["failure_cause"] in FAILURE_CAUSES
    assert doc["observed_cost_micros"] == 0
