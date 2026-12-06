# SPDX-License-Identifier: Apache-2.0
"""Generator tests: a fake Ollama on 127.0.0.1 answers deterministically and records every prompt."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest

from abundance_worker import eval_gen
from abundance_worker.eval_gen import PlanError, generate
from tests.fake_server import FakeProvider

REFERENCE = "GOLD-REFERENCE-9417"


def _respond(body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
    prompt = body["prompt"]
    if "candidate answers" in prompt:
        return 200, {"response": "final-answer"}
    for k in (1, 2, 3):
        if f"[variant {k}] " in prompt:
            return 200, {"response": f"cand-{k}"}
    return 200, {"response": "plain-answer"}


def _plan(base_url: str, arms: dict[str, int], budget_tokens: int = 10_000) -> dict[str, Any]:
    return {
        "schema": eval_gen.PLAN_SCHEMA,
        "arms": arms,
        "budget_tokens": budget_tokens,
        "items": [
            {"id": "t1", "question": "What is 2 plus 2?"},
            {"id": "t2", "question": "Name the colour of grass."},
        ],
        "config": {
            "adapter": "ollama",
            "timeout_s": 5,
            "ollama": {"base_url": base_url, "model": "fake-model", "max_output_tokens": 16},
        },
    }


def test_all_arms_produce_declared_attempt_counts() -> None:
    with FakeProvider(_respond) as provider:
        out = generate(_plan(provider.base_url, {"S1": 1, "S2": 3, "S3": 3, "S4": 1}))
    by_arm: dict[str, list[dict[str, Any]]] = {}
    for att in out["attempts"]:
        by_arm.setdefault(att["arm"], []).append(att)
    assert {arm: len(v) for arm, v in by_arm.items()} == {"S1": 2, "S2": 6, "S3": 6, "S4": 2}
    assert all(a["status"] == "submitted" for a in out["attempts"])
    assert all(a["cost_micros"] == 0 for a in out["attempts"])
    assert out["budget"]["calls"] == 16
    assert out["budget"]["tokens_observed"] is None


def test_s4_sees_only_s3_candidates_and_never_reference() -> None:
    with FakeProvider(_respond) as provider:
        generate(_plan(provider.base_url, {"S3": 3, "S4": 1}))
        prompts = [r["body"]["prompt"] for r in provider.requests]
    reviews = [p for p in prompts if "candidate answers" in p]
    assert len(reviews) == 2
    for review in reviews:
        assert "- cand-1" in review and "- cand-2" in review and "- cand-3" in review
        assert "plain-answer" not in review
    assert all(REFERENCE not in p for p in prompts)


def test_no_request_carries_an_answer_key() -> None:
    with FakeProvider(_respond) as provider:
        generate(_plan(provider.base_url, {"S1": 1, "S2": 3, "S3": 3, "S4": 1}))
        prompts = [r["body"]["prompt"] for r in provider.requests]
    assert len(prompts) == 16
    assert all(REFERENCE not in p for p in prompts)


def test_item_with_reference_answer_is_refused_before_any_call() -> None:
    with FakeProvider(_respond) as provider:
        plan = _plan(provider.base_url, {"S1": 1})
        plan["items"][0]["answer"] = REFERENCE
        with pytest.raises(PlanError, match="reference answers are refused"):
            generate(plan)
        assert provider.requests == []


def test_s4_without_s3_is_refused() -> None:
    with FakeProvider(_respond) as provider, pytest.raises(PlanError, match="S3 must be in the plan"):
        generate(_plan(provider.base_url, {"S4": 1}))


def test_token_budget_is_enforced_and_recorded() -> None:
    with FakeProvider(_respond) as provider:
        out = generate(_plan(provider.base_url, {"S1": 1, "S2": 3}, budget_tokens=60))
        sent = len(provider.requests)
    refused = [a for a in out["attempts"] if a["failure_cause"] == "budget_exceeded"]
    assert refused, "a budget of 60 tokens must refuse some calls"
    assert out["budget"]["refused"] == len(refused)
    assert out["budget"]["calls"] == sent
    assert out["budget"]["spent_tokens_estimated"] <= 60
    assert all(a["status"] == "failed" and a["answer"] is None for a in refused)


def test_paid_adapter_without_consent_is_refused_and_sends_nothing() -> None:
    plan = _plan("http://127.0.0.1:9", {"S1": 1})
    plan["config"] = {"adapter": "openai-compatible", "openai": {"base_url": "https://example.invalid", "model": "m"}}
    with pytest.raises(PlanError):
        generate(plan)


def test_cli_writes_output_file(tmp_path: Path) -> None:
    with FakeProvider(_respond) as provider:
        plan_path = tmp_path / "plan.json"
        out_path = tmp_path / "out" / "attempts.json"
        plan_path.write_text(json.dumps(_plan(provider.base_url, {"S1": 1})), encoding="utf-8")
        assert eval_gen.main(["--plan", str(plan_path), "--out", str(out_path)]) == 0
    doc = json.loads(out_path.read_text(encoding="utf-8"))
    assert doc["schema"] == eval_gen.OUT_SCHEMA
    assert len(doc["attempts"]) == 2
