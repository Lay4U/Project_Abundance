# SPDX-License-Identifier: Apache-2.0
import json
from pathlib import Path

from abundance_worker import cli
from tests.fake_server import FakeProvider

REPO = Path(__file__).resolve().parents[2]
FIXTURE = REPO / "campaigns" / "first-benchmark" / "fixture" / "qa.jsonl"


def _write_config(tmp_path, config):
    path = tmp_path / "config.json"
    path.write_text(json.dumps(config), encoding="utf-8")
    return path


def test_none_run_is_deterministic_zero_cost_and_names_the_executor(tmp_path):
    config = _write_config(tmp_path, {"adapter": "none", "budget_micros": 0})
    out1, out2 = tmp_path / "r1.json", tmp_path / "r2.json"
    assert cli.main(["run", "--dataset", str(FIXTURE), "--config", str(config), "--out", str(out1)]) == 0
    assert cli.main(["run", "--dataset", str(FIXTURE), "--config", str(config), "--out", str(out2)]) == 0
    assert out1.read_bytes() == out2.read_bytes()
    doc = json.loads(out1.read_text(encoding="utf-8"))
    assert doc["status"] == "succeeded"
    assert doc["executor"] == "exact-match-eval-v1"
    assert doc["executor_sha256"] == cli.executor_sha256()
    assert doc["total"] == 20
    # Run-environment facts are not in the hashed result.
    assert "cost" not in doc and "timeout_s" not in doc and "observed_cost_micros" not in doc
    assert doc["schema"] == "abundance-worker-result/2"


def test_paid_adapter_is_refused_without_allow_paid(tmp_path, capsys):
    config = _write_config(tmp_path, {"adapter": "openai-compatible", "budget_micros": 1000})
    code = cli.main(["run", "--dataset", str(FIXTURE), "--config", str(config), "--out", str(tmp_path / "o.json")])
    assert code == 2
    assert not (tmp_path / "o.json").exists()
    assert "allow_paid" in capsys.readouterr().err


def test_missing_api_key_names_the_variable_but_never_prints_a_value(tmp_path, monkeypatch, capsys):
    monkeypatch.delenv("ABUNDANCE_TEST_KEY_ABSENT", raising=False)
    config = _write_config(
        tmp_path,
        {
            "adapter": "openai-compatible",
            "allow_paid": True,
            "budget_micros": 1000,
            "openai": {
                "base_url": "https://api.example.invalid/v1",
                "model": "m",
                "api_key_env": "ABUNDANCE_TEST_KEY_ABSENT",
                "price_in_micros_per_mtok": 1,
                "price_out_micros_per_mtok": 1,
            },
        },
    )
    code = cli.main(["run", "--dataset", str(FIXTURE), "--config", str(config), "--out", str(tmp_path / "o.json")])
    assert code == 2
    assert "ABUNDANCE_TEST_KEY_ABSENT" in capsys.readouterr().err


def test_paid_run_against_a_loopback_fake_writes_no_secret_and_stops_at_budget(tmp_path, monkeypatch):
    secret = "test-secret-value-0123456789"
    monkeypatch.setenv("ABUNDANCE_TEST_KEY", secret)

    def respond(body):
        return 200, {
            "choices": [{"message": {"content": "answer"}}],
            "usage": {"prompt_tokens": 1, "completion_tokens": 1},
        }

    with FakeProvider(respond) as fake:
        config = _write_config(
            tmp_path,
            {
                "adapter": "openai-compatible",
                "allow_paid": True,
                # Each call reserves about 130 micro-USD (prompt bytes + 32 template
                # tokens + 8 output) and settles about 2, so a 160 micro-USD budget
                # stops the run partway through the fixture.
                "budget_micros": 160,
                "openai": {
                    "base_url": fake.base_url,
                    "model": "fake",
                    "api_key_env": "ABUNDANCE_TEST_KEY",
                    "price_in_micros_per_mtok": 1_000_000,
                    "price_out_micros_per_mtok": 1_000_000,
                    "max_output_tokens": 8,
                },
            },
        )
        out = tmp_path / "paid.json"
        assert cli.main(["run", "--dataset", str(FIXTURE), "--config", str(config), "--out", str(out)]) == 0
    text = out.read_text(encoding="utf-8")
    doc = json.loads(text)
    assert secret not in text
    assert doc["status"] == "failed"
    assert doc["failure_code"] == "BUDGET_EXCEEDED"
    assert 0 < doc["completed"] < 20
    assert len(fake.requests) == doc["completed"]


def test_outbound_scrubber_blocks_a_result_that_would_publish_an_email(tmp_path):
    # A prediction that looks like a personal e-mail address must not leave the worker.
    class Leaky(cli.NoneAdapter):
        def predict(self, item, budget):
            return "ops@example.org"

    original = cli.NoneAdapter
    cli.NoneAdapter = Leaky
    try:
        config = _write_config(tmp_path, {"adapter": "none"})
        out = tmp_path / "blocked.json"
        assert cli.main(["run", "--dataset", str(FIXTURE), "--config", str(config), "--out", str(out)]) == 0
    finally:
        cli.NoneAdapter = original
    doc = json.loads(out.read_text(encoding="utf-8"))
    assert doc["status"] == "failed"
    assert doc["failure_code"] == "OUTBOUND_BLOCKED"
    assert doc["blocked_kind"] == "email"
    assert "items" not in doc
