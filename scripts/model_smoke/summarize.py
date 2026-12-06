# SPDX-License-Identifier: Apache-2.0
"""Write summary.md and summary.json for one model smoke run. Stdlib only.

Every heading carries LABEL. Reads the files that smoke.sh produced; it never
opens a held-out file.
"""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path

LABEL = "SIMULATED tiny-model smoke — not capability evidence; dev split only; held-out answers never used"


def load(path: Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


def pct(ppm: int | None) -> str:
    return "n/a" if ppm is None else f"{ppm / 10000:.1f}%"


def call_counts(out: Path) -> dict[str, dict[str, int]]:
    """Per-arm attempt counts from each arm's results.jsonl (one record per attempt)."""
    per_arm: dict[str, dict[str, int]] = {}
    for arm in ("S1", "S2", "S3", "S4"):
        path = out / "generated" / arm / "results.jsonl"
        if not path.exists():
            continue
        c = {"attempts": 0, "submitted": 0, "refused": 0}
        for line in path.read_text(encoding="utf-8").splitlines():
            if not line.strip():
                continue
            rec = json.loads(line)
            outcome = rec.get("outcome")
            status = outcome.get("status") if isinstance(outcome, dict) else outcome
            cause = (
                outcome.get("failure_cause")
                if isinstance(outcome, dict)
                else rec.get("failure_cause")
            )
            c["attempts"] += 1
            if status == "submitted":
                c["submitted"] += 1
            if cause == "budget_exceeded":
                c["refused"] += 1
        per_arm[arm] = c
    return per_arm


def build(out: Path, args: argparse.Namespace) -> tuple[dict, str]:
    adapter_result = load(out / "adapter" / "result.json")
    adapter_meta = (
        load(out / "adapter" / "meta.json")
        if (out / "adapter" / "meta.json").exists()
        else {}
    )
    gen = load(out / "generated" / "generation.json")
    origin = load(out / "generated" / "origin.json")
    report_path = out / "eval" / "report.json"
    report = load(report_path)
    report_digest = hashlib.sha256(report_path.read_bytes()).hexdigest()
    ollama_path = out / "ollama.json"
    ollama = load(ollama_path) if ollama_path.exists() else None

    arms = [
        {
            "arm": a["arm"],
            "provenance": a.get("provenance"),
            "accuracy_ppm": a.get("accuracy_ppm"),
            "pass_at_k_ppm": a.get("pass_at_k_ppm"),
            "task_outcomes": a.get("task_outcomes"),
            "attempt_outcomes": a.get("attempt_outcomes"),
            "min_family_ppm": a.get("min_family_ppm"),
            "latency": a.get("latency"),
        }
        for a in report.get("arms", [])
    ]
    comparisons = [
        {
            "subject": c["subject"],
            "baseline": c["baseline"],
            "delta_ppm": c["delta_ppm"],
            "ci95_low_ppm": c["ci95_low_ppm"],
            "ci95_high_ppm": c["ci95_high_ppm"],
            "mcnemar_p_ppm": c["mcnemar_p_ppm"],
            "holm_p_ppm": c["holm_p_ppm"],
        }
        for c in report.get("comparisons", [])
    ]
    counts = call_counts(out)
    doc = {
        "label": LABEL,
        "adapter": args.adapter,
        "model": args.model,
        "ollama": ollama,
        "wall_seconds": {
            "total": args.total_seconds,
            "generate": args.generate_seconds,
            "eval": args.eval_seconds,
        },
        "adapter_smoke": {
            "status": adapter_result.get("status"),
            "total": adapter_result.get("total"),
            "completed": adapter_result.get(
                "completed",
                adapter_result.get("total")
                if adapter_result.get("status") == "succeeded"
                else None,
            ),
            "failure_code": adapter_result.get("failure_code"),
            "meta": adapter_meta,
        },
        "generation": {
            "origin": origin.get("origin", origin),
            "budget_tokens": gen["budget_tokens"],
            "spent_tokens_estimated": gen["spent_tokens_estimated"],
            "calls": gen["calls"],
            "refused": gen["refused"],
            "per_arm": counts,
        },
        "eval": {
            "report_sha256": report_digest,
            "label": report.get("label"),
            "tasks": report.get("tasks"),
            "bootstrap": report.get("bootstrap"),
            "arms": arms,
            "comparisons": comparisons,
            "notes": report.get("notes", []),
        },
    }

    lines = ["# Model smoke summary", "", f"**{LABEL}**", ""]
    lines += [f"## Run — {LABEL}", ""]
    lines += [
        f"- adapter: `{args.adapter}`, model: `{args.model}`",
        f"- wall time: total {args.total_seconds} s, generate {args.generate_seconds} s, eval {args.eval_seconds} s",
        "- cost: 0 (local model; no paid adapter is configured)",
    ]
    if ollama:
        lines += [
            f"- ollama {ollama['ollama_version']}, model digest `{ollama['model_digest']}`",
            f"- model licence first line: {ollama['license_first_line']}",
        ]
    lines += ["", f"## Adapter smoke — {LABEL}", ""]
    lines += [
        f"- status `{doc['adapter_smoke']['status']}`, completed {doc['adapter_smoke']['completed']} of {doc['adapter_smoke']['total']}",
        f"- failure code: {doc['adapter_smoke']['failure_code'] or 'none'}",
    ]
    lines += ["", f"## Generation (S1-S4) — {LABEL}", ""]
    lines += [
        f"- origin: `{doc['generation']['origin']}`",
        f"- calls {doc['generation']['calls']}, refused by budget {doc['generation']['refused']}, "
        f"estimated tokens {doc['generation']['spent_tokens_estimated']} of {doc['generation']['budget_tokens']}",
        "",
        "| arm | attempts | submitted | refused by budget |",
        "|---|---|---|---|",
    ]
    for arm in sorted(counts):
        c = counts[arm]
        lines.append(f"| {arm} | {c['attempts']} | {c['submitted']} | {c['refused']} |")
    lines += [
        "",
        f"## Scores per arm (dev split) — {LABEL}",
        "",
        f"Report sha256: `{report_digest}`",
        "",
    ]
    lines += [
        "| arm | provenance | accuracy | pass@k | min family | correct / wrong / failed / timeout / incomplete |",
        "|---|---|---|---|---|---|",
    ]
    for a in arms:
        t = a["task_outcomes"] or {}
        lines.append(
            f"| {a['arm']} | {a['provenance']} | {pct(a['accuracy_ppm'])} | {pct(a['pass_at_k_ppm'])} | "
            f"{pct(a['min_family_ppm'])} | {t.get('correct')} / {t.get('wrong')} / {t.get('failed')} / "
            f"{t.get('timeout')} / {t.get('incomplete')} |"
        )
    lines += ["", f"## Paired comparisons with 95% CI — {LABEL}", ""]
    lines += [
        "| subject | baseline | delta | 95% CI | McNemar p | Holm p |",
        "|---|---|---|---|---|---|",
    ]
    for c in comparisons:
        lines.append(
            f"| {c['subject']} | {c['baseline']} | {pct(c['delta_ppm'])} | "
            f"[{pct(c['ci95_low_ppm'])}, {pct(c['ci95_high_ppm'])}] | {pct(c['mcnemar_p_ppm'])} | {pct(c['holm_p_ppm'])} |"
        )
    lines += [
        "",
        f"## Limitations — {LABEL}",
        "",
        "- A 0.5B-parameter model on 24 dev tasks says nothing about capability or about S2-S4 benefit.",
        "- Token counts are estimates; adapters report none.",
        "- Only the dev split is generated and scored. Held-out files are not read.",
    ]
    return doc, "\n".join(lines) + "\n"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--adapter", required=True)
    parser.add_argument("--model", required=True)
    parser.add_argument("--generate-seconds", type=int, required=True)
    parser.add_argument("--eval-seconds", type=int, required=True)
    parser.add_argument("--total-seconds", type=int, required=True)
    args = parser.parse_args(argv)

    doc, md = build(args.out, args)
    summary = args.out / "summary"
    summary.mkdir(parents=True, exist_ok=True)
    (summary / "summary.json").write_text(
        json.dumps(doc, indent=2, sort_keys=True) + "\n", encoding="utf-8"
    )
    (summary / "summary.md").write_text(md, encoding="utf-8")
    print(f"summary: {summary / 'summary.md'}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
