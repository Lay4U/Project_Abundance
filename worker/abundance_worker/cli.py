# SPDX-License-Identifier: Apache-2.0
"""Worker entry point: `python -m abundance_worker run --dataset F --config F --out F`.

The Go side writes the dataset and config into a per-task workspace, runs this
module with a scrubbed environment, and reads the result file. Exit codes:
0 = a result file was written (its `status` says succeeded or failed),
2 = the job could not start (bad arguments, dataset, or config). No result file.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import sys
from pathlib import Path
from typing import Any

from abundance_worker import exact_match
from abundance_worker.adapters import (
    AdapterError,
    AdapterTimeout,
    NoneAdapter,
    OllamaAdapter,
    OpenAICompatibleAdapter,
    result_contract,
)
from abundance_worker.budget import Budget, BudgetExceeded
from abundance_worker.scrub import OutboundBlocked, check_outbound

RESULT_SCHEMA = "abundance-worker-result/1"
DEFAULT_TIMEOUT_S = 30.0
DEFAULT_MAX_OUTPUT_TOKENS = 32
EXECUTOR_FILE = Path(exact_match.__file__)


class JobConfigError(ValueError):
    """The job cannot start. Reported on stderr with exit code 2."""


def executor_sha256() -> str:
    return hashlib.sha256(EXECUTOR_FILE.read_bytes()).hexdigest()


def build_adapter(config: dict[str, Any]) -> tuple[Any, str | None]:
    """Return (adapter, secret_value_or_None). The secret is never written to a result."""
    name = config.get("adapter", "none")
    timeout_s = float(config.get("timeout_s", DEFAULT_TIMEOUT_S))
    if name == "none":
        return NoneAdapter(), None
    if name == "ollama":
        section = _section(config, "ollama")
        try:
            return (
                OllamaAdapter(
                    str(section["base_url"]),
                    str(section["model"]),
                    timeout_s,
                    int(section.get("max_output_tokens", DEFAULT_MAX_OUTPUT_TOKENS)),
                ),
                None,
            )
        except (KeyError, ValueError) as exc:
            raise JobConfigError(f"ollama config: {exc}") from exc
    if name == "openai-compatible":
        if config.get("allow_paid") is not True:
            raise JobConfigError("the openai-compatible adapter requires allow_paid=true")
        section = _section(config, "openai")
        env_name = str(section.get("api_key_env", ""))
        secret = os.environ.get(env_name, "") if env_name else ""
        if not secret:
            # Name the variable, never its value.
            raise JobConfigError(f"API key environment variable {env_name!r} is not set")
        try:
            adapter = OpenAICompatibleAdapter(
                str(section["base_url"]),
                str(section["model"]),
                secret,
                int(section["price_in_micros_per_mtok"]),
                int(section["price_out_micros_per_mtok"]),
                int(section.get("max_output_tokens", DEFAULT_MAX_OUTPUT_TOKENS)),
                timeout_s,
            )
        except (KeyError, ValueError) as exc:
            raise JobConfigError(f"openai config: {exc}") from exc
        return adapter, secret
    raise JobConfigError(f"unknown adapter {name!r}")


def _section(config: dict[str, Any], name: str) -> dict[str, Any]:
    section = config.get(name)
    if not isinstance(section, dict):
        raise JobConfigError(f"config is missing the {name!r} section")
    return section


def run_job(dataset_path: Path, config: dict[str, Any], out_path: Path) -> dict[str, Any]:
    """Run one job and write the result file. Returns the result document."""
    raw = dataset_path.read_bytes()
    try:
        items = exact_match.load_dataset(raw.decode("utf-8"))
    except (UnicodeDecodeError, exact_match.DatasetError) as exc:
        raise JobConfigError(f"dataset: {exc}") from exc
    adapter, secret = build_adapter(config)
    timeout_s = float(config.get("timeout_s", DEFAULT_TIMEOUT_S))
    initial_spent = int(config.get("spent_micros", 0))
    budget = Budget(int(config.get("budget_micros", 0)), initial_spent)

    predictions: dict[str, str] = {}
    failure_code: str | None = None
    for item in items:
        try:
            predictions[item["id"]] = adapter.predict(item, budget)
        except BudgetExceeded:
            failure_code = "BUDGET_EXCEEDED"
        except AdapterTimeout:
            failure_code = "TIMEOUT"
        except AdapterError:
            failure_code = "PROVIDER_ERROR"
        if failure_code is not None:
            break

    doc = _result_doc(adapter, timeout_s, raw, items, predictions, failure_code, budget, initial_spent)
    secrets = [secret] if secret else []
    try:
        check_outbound(doc, secrets=secrets)
    except OutboundBlocked as exc:
        doc = _result_doc(adapter, timeout_s, raw, items, {}, "OUTBOUND_BLOCKED", budget, initial_spent)
        doc["blocked_kind"] = exc.kind

    out_path.parent.mkdir(parents=True, exist_ok=True)
    text = json.dumps(doc, sort_keys=True, ensure_ascii=False, separators=(",", ":")) + "\n"
    out_path.write_bytes(text.encode("utf-8"))
    return doc


def _result_doc(
    adapter: Any,
    timeout_s: float,
    raw: bytes,
    items: list[dict[str, str]],
    predictions: dict[str, str],
    failure_code: str | None,
    budget: Budget,
    initial_spent: int,
) -> dict[str, Any]:
    doc: dict[str, Any] = {
        "schema": RESULT_SCHEMA,
        "executor": exact_match.EXECUTOR_ID,
        "executor_sha256": executor_sha256(),
        "adapter": adapter.name,
        "dataset_sha256": hashlib.sha256(raw).hexdigest(),
        "metric": exact_match.METRIC,
        "cost": {
            "spent_micros_this_run": budget.spent_micros - initial_spent,
            "unknown_micros_this_run": budget.unknown_micros,
            "reserved_micros_open": budget.reserved_micros,
        },
    }
    doc.update(
        result_contract(
            adapter,
            timeout_s=timeout_s,
            budget_micros=budget.limit_micros,
            failure_code=failure_code,
            spent_micros_this_run=budget.spent_micros - initial_spent,
            unknown_micros_this_run=budget.unknown_micros,
            reserved_micros_open=budget.reserved_micros,
        )
    )
    if failure_code is None:
        scored = exact_match.score(items, predictions)
        doc.update({"status": "succeeded", **scored})
    else:
        doc.update(
            {
                "status": "failed",
                "failure_code": failure_code,
                "total": len(items),
                "completed": len(predictions),
            }
        )
    return doc


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="abundance_worker")
    sub = parser.add_subparsers(dest="command", required=True)
    run = sub.add_parser("run", help="score one dataset with one adapter")
    run.add_argument("--dataset", required=True, type=Path)
    run.add_argument("--config", required=True, type=Path)
    run.add_argument("--out", required=True, type=Path)
    args = parser.parse_args(argv)
    try:
        config = json.loads(args.config.read_text(encoding="utf-8"))
        if not isinstance(config, dict):
            raise JobConfigError("config must be a JSON object")
        run_job(args.dataset, config, args.out)
    except (OSError, json.JSONDecodeError, JobConfigError) as exc:
        print(f"abundance_worker: {exc}", file=sys.stderr)
        return 2
    return 0
