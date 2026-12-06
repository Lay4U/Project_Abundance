# SPDX-License-Identifier: Apache-2.0
"""Submission generator for the collective evaluation harness (S1-S4).

`python -m abundance_worker eval-gen --plan F --out F` reads a plan written by
the Go side and writes every attempt the plan asks for. The plan carries only
public task inputs (id and question). A reference answer has no field in the
plan, and any item that carries an "answer" key is refused.

Calls go through the existing adapters (cli.build_adapter), so consent, paid
rules, outbound scrubbing and the budget class are the worker's own. This module
adds only the arm schedule, the prompt variants and the token budget.

Arms, per task:
  S1  one attempt, the plain prompt.
  S2  k attempts, the same plain prompt (majority vote on the Go side).
  S3  k attempts, each with a declared prompt variant "[variant i] " (i = 1..k).
  S4  one review attempt. Its question lists the S3 candidate answers and never
      the reference answer.

The token budget is a pre-call estimate: ceil(len(prompt) / 4) + max_output_tokens
per call. No adapter reports token counts, so observed tokens are null. A call
that would exceed the budget is not sent; its attempt is recorded as failed with
cause budget_exceeded, and no further call is made for that budget.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import sys
import time
from pathlib import Path
from typing import Any

from abundance_worker.adapters import (
    AdapterError,
    AdapterTimeout,
    prompt_for,
)
from abundance_worker.budget import Budget, BudgetExceeded
from abundance_worker.cli import JobConfigError, build_adapter

PLAN_SCHEMA = "abundance-eval-gen-plan/1"
OUT_SCHEMA = "abundance-eval-gen-out/1"
ARM_ORDER = ("S1", "S2", "S3", "S4")
VARIANT_PREFIX = "[variant {n}] "
REVIEW_PREFIX = "Several independent attempts gave these candidate answers:\n"
REVIEW_SUFFIX = "\nGive one final answer to the question below.\n"
CHARS_PER_TOKEN = 4


class PlanError(ValueError):
    """The plan is malformed or breaks a generator rule. Nothing is called."""


def _estimate_tokens(prompt_text: str, max_output_tokens: int) -> int:
    return math.ceil(len(prompt_text) / CHARS_PER_TOKEN) + max_output_tokens


def _validate_plan(plan: dict[str, Any]) -> None:
    if plan.get("schema") != PLAN_SCHEMA:
        raise PlanError(f"plan schema {plan.get('schema')!r}, expected {PLAN_SCHEMA}")
    arms = plan.get("arms")
    if not isinstance(arms, dict) or not arms:
        raise PlanError("plan has no arms")
    for name, attempts in arms.items():
        if name not in ARM_ORDER:
            raise PlanError(f"unknown arm {name!r}")
        if not isinstance(attempts, int) or attempts < 1:
            raise PlanError(f"arm {name} needs a positive attempt count")
    if "S4" in arms and "S3" not in arms:
        raise PlanError("S4 reviews the S3 candidates, so S3 must be in the plan")
    if not isinstance(plan.get("budget_tokens"), int) or plan["budget_tokens"] < 0:
        raise PlanError("budget_tokens must be a non-negative integer")
    items = plan.get("items")
    if not isinstance(items, list) or not items:
        raise PlanError("plan has no items")
    for item in items:
        if not isinstance(item, dict) or "answer" in item:
            raise PlanError("items must carry only id and question; reference answers are refused")
        if not isinstance(item.get("id"), str) or not isinstance(item.get("question"), str):
            raise PlanError("each item needs string id and question")
    if not isinstance(plan.get("config"), dict):
        raise PlanError("plan needs the worker config object")


def generate(plan: dict[str, Any]) -> dict[str, Any]:
    """Run every attempt the plan declares and return the attempt list and budget record."""
    _validate_plan(plan)
    config = plan["config"]
    try:
        adapter, _secret = build_adapter(config)
    except JobConfigError as exc:
        raise PlanError(str(exc)) from exc
    max_out = int(getattr(adapter, "max_output_tokens", None) or 32)
    budget = Budget(int(config.get("budget_micros", 0)), int(config.get("spent_micros", 0)))
    token_budget = int(plan["budget_tokens"])
    spent_tokens = 0
    calls = 0
    refused = 0
    attempts: list[dict[str, Any]] = []
    arms: dict[str, int] = plan["arms"]

    def call(arm: str, item_id: str, attempt: int, question: str) -> dict[str, Any]:
        nonlocal spent_tokens, calls, refused
        prompt = prompt_for(question)
        est = _estimate_tokens(prompt, max_out)
        record: dict[str, Any] = {
            "arm": arm,
            "task_id": item_id,
            "attempt": attempt,
            "prompt_sha256": _sha(prompt),
            "estimated_tokens": est,
            "answer": None,
            "status": "failed",
            "failure_cause": None,
            "elapsed_ms": None,
            "cost_micros": None,
        }
        if spent_tokens + est > token_budget:
            refused += 1
            record["failure_cause"] = "budget_exceeded"
            return record
        spent_tokens += est
        calls += 1
        started = time.monotonic()
        before = budget.spent_micros
        try:
            answer = adapter.predict({"id": item_id, "question": question}, budget)
        except BudgetExceeded:
            record["failure_cause"] = "budget_exceeded"
        except AdapterTimeout:
            record["status"] = "timeout"
            record["failure_cause"] = "timeout"
        except AdapterError:
            record["failure_cause"] = "provider_error"
        else:
            record["status"] = "submitted"
            record["answer"] = answer
            record["failure_cause"] = "none"
        record["elapsed_ms"] = int((time.monotonic() - started) * 1000)
        known = budget.unknown_micros == 0 and budget.reserved_micros == 0
        record["cost_micros"] = (budget.spent_micros - before) if known else None
        return record

    s3_answers: dict[str, list[str]] = {}
    for item in plan["items"]:
        task_id = item["id"]
        question = item["question"]
        if "S1" in arms:
            attempts.append(call("S1", task_id, 1, question))
        if "S2" in arms:
            for k in range(1, arms["S2"] + 1):
                attempts.append(call("S2", task_id, k, question))
        if "S3" in arms:
            s3_answers[task_id] = []
            for k in range(1, arms["S3"] + 1):
                rec = call("S3", task_id, k, VARIANT_PREFIX.format(n=k) + question)
                attempts.append(rec)
                if rec["status"] == "submitted":
                    s3_answers[task_id].append(rec["answer"])
        if "S4" in arms:
            candidates = "".join(f"- {c}\n" for c in s3_answers.get(task_id, []))
            review = REVIEW_PREFIX + candidates + REVIEW_SUFFIX + question
            attempts.append(call("S4", task_id, 1, review))

    return {
        "schema": OUT_SCHEMA,
        "model_id": adapter.model_id,
        "provider": adapter.provider,
        "adapter": adapter.name,
        "max_output_tokens": max_out,
        "attempts": attempts,
        "budget": {
            "budget_tokens": token_budget,
            "spent_tokens_estimated": spent_tokens,
            "calls": calls,
            "refused": refused,
            "tokens_observed": None,
        },
    }


def _sha(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="abundance_worker eval-gen")
    parser.add_argument("--plan", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    args = parser.parse_args(argv)
    try:
        plan = json.loads(args.plan.read_text(encoding="utf-8"))
        if not isinstance(plan, dict):
            raise PlanError("plan must be a JSON object")
        result = generate(plan)
    except (OSError, json.JSONDecodeError, PlanError) as exc:
        print(f"abundance_worker eval-gen: {exc}", file=sys.stderr)
        return 2
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(result, sort_keys=True, ensure_ascii=False) + "\n", encoding="utf-8")
    return 0
