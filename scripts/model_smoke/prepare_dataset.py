# SPDX-License-Identifier: Apache-2.0
"""Write the first N dev items of a campaign as a worker dataset (id, question, answer).

Dev split only. This script never opens a held-out file. Stdlib only.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path


def read_jsonl(path: Path) -> list[dict]:
    rows = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if line.strip():
            rows.append(json.loads(line))
    return rows


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--campaign", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--count", type=int, default=2)
    args = parser.parse_args(argv)

    dev = args.campaign / "dev"
    tasks = read_jsonl(dev / "tasks.jsonl")
    answers = {
        row["task_id"]: row["answer"] for row in read_jsonl(dev / "answers.jsonl")
    }
    rows = []
    for task in tasks[: args.count]:
        if task.get("split") != "dev":
            raise SystemExit(f"task {task.get('task_id')!r} is not a dev task")
        rows.append(
            {
                "id": task["task_id"],
                "question": task["input"]["prompt"],
                "answer": answers[task["task_id"]],
            }
        )
    if not rows:
        raise SystemExit("no dev tasks found")
    args.out.parent.mkdir(parents=True, exist_ok=True)
    text = "".join(
        json.dumps(row, ensure_ascii=False, sort_keys=True) + "\n" for row in rows
    )
    args.out.write_text(text, encoding="utf-8")
    print(f"dataset: {len(rows)} dev items -> {args.out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
