# SPDX-License-Identifier: Apache-2.0
"""exact-match-eval-v1: the approved executor for public Q/A fixtures.

This file is the executor code the Go side allowlists by sha256
(internal/policy/executors.go). Editing it changes the hash, and the Go side
then refuses to run it until a reviewed release updates the allowlist.
"""

from __future__ import annotations

import json
import re

EXECUTOR_ID = "exact-match-eval-v1"
METRIC = "exact_match"

_SPACES = re.compile(r"\s+")
_TRAILING_PUNCTUATION = ".!?"


class DatasetError(ValueError):
    """The dataset is not a list of {id, question, answer} JSON lines."""


def normalize(text: str) -> str:
    """Case, whitespace and trailing sentence punctuation are not significant."""
    collapsed = _SPACES.sub(" ", str(text)).strip().casefold()
    return collapsed.rstrip(_TRAILING_PUNCTUATION).rstrip()


def load_dataset(text: str) -> list[dict]:
    items: list[dict] = []
    seen: set[str] = set()
    for lineno, line in enumerate(text.splitlines(), start=1):
        if not line.strip():
            continue
        try:
            obj = json.loads(line)
        except json.JSONDecodeError as exc:
            raise DatasetError(f"line {lineno}: not JSON ({exc.msg})") from exc
        if not isinstance(obj, dict):
            raise DatasetError(f"line {lineno}: not a JSON object")
        for key in ("id", "question", "answer"):
            if not isinstance(obj.get(key), str) or not obj[key]:
                raise DatasetError(f"line {lineno}: missing string field {key!r}")
        if obj["id"] in seen:
            raise DatasetError(f"line {lineno}: duplicate id {obj['id']!r}")
        seen.add(obj["id"])
        items.append({"id": obj["id"], "question": obj["question"], "answer": obj["answer"]})
    if not items:
        raise DatasetError("dataset has no items")
    return items


def score(items: list[dict], predictions: dict[str, str]) -> dict:
    """Exact match after normalization. Score is an integer in parts per million."""
    rows = []
    correct = 0
    for item in items:
        predicted = predictions.get(item["id"], "")
        is_correct = normalize(predicted) == normalize(item["answer"])
        correct += int(is_correct)
        rows.append({"id": item["id"], "predicted": predicted, "correct": is_correct})
    total = len(items)
    return {
        "total": total,
        "correct": correct,
        "score_ppm": correct * 1_000_000 // total,
        "items": rows,
    }
