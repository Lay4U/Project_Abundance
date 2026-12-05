# SPDX-License-Identifier: Apache-2.0
import json
from pathlib import Path

import pytest

from abundance_worker import exact_match as em


def test_normalize_ignores_case_space_and_trailing_punctuation():
    assert em.normalize("  Carbon   Dioxide. ") == "carbon dioxide"
    assert em.normalize("Paris!") == em.normalize("paris")


def test_load_dataset_accepts_well_formed_lines():
    text = '{"id":"a","question":"Q?","answer":"A"}\n\n{"id":"b","question":"Q2","answer":"B"}\n'
    items = em.load_dataset(text)
    assert [i["id"] for i in items] == ["a", "b"]


@pytest.mark.parametrize(
    "text",
    [
        "",
        "not json",
        "[1,2]",
        '{"id":"a","question":"Q"}',
        '{"id":"","question":"Q","answer":"A"}',
        '{"id":"a","question":"Q","answer":"A"}\n{"id":"a","question":"Q","answer":"A"}',
    ],
)
def test_load_dataset_rejects_malformed_input(text):
    with pytest.raises(em.DatasetError):
        em.load_dataset(text)


def test_score_is_exact_match_in_parts_per_million():
    items = [
        {"id": "1", "question": "q", "answer": "Paris"},
        {"id": "2", "question": "q", "answer": "6"},
        {"id": "3", "question": "q", "answer": "Mars"},
        {"id": "4", "question": "q", "answer": "2"},
    ]
    result = em.score(items, {"1": "paris", "2": "7", "3": "Mars.", "4": ""})
    assert result["total"] == 4
    assert result["correct"] == 2
    assert result["score_ppm"] == 500_000
    assert [row["correct"] for row in result["items"]] == [True, False, True, False]


FIXTURE = Path(__file__).resolve().parents[2] / "campaigns" / "first-benchmark" / "fixture" / "qa.jsonl"


def test_fixture_is_twenty_synthetic_cc0_items():
    text = FIXTURE.read_text(encoding="utf-8")
    items = em.load_dataset(text)
    assert len(items) == 20
    rows = [json.loads(line) for line in text.splitlines()]
    assert all(r["source"] == "synthetic" and r["license"] == "CC0-1.0" for r in rows)
