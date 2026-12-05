# SPDX-License-Identifier: Apache-2.0
"""Fail on any reachable Go vulnerability that is not in the reviewed allowlist.

Usage: govulncheck -format json ./... | python scripts/govulncheck_gate.py
Allowlist: scripts/govulncheck_allowlist.json  ({"GO-YYYY-NNNN": "reason + review date"})
"""
import json
import pathlib
import sys

ALLOW = json.loads((pathlib.Path(__file__).parent / "govulncheck_allowlist.json").read_text(encoding="utf-8"))


def reachable_ids(stream: str) -> set[str]:
    dec, idx, ids, saw_config = json.JSONDecoder(), 0, set(), False
    while idx < len(stream):
        while idx < len(stream) and stream[idx].isspace():
            idx += 1
        if idx >= len(stream):
            break
        obj, idx = dec.raw_decode(stream, idx)
        saw_config = saw_config or "config" in obj
        finding = obj.get("finding")
        # a finding whose trace reaches a function (not just module/package) is "reachable"
        if finding and finding.get("trace") and finding["trace"][0].get("function"):
            ids.add(finding["osv"])
    if not saw_config:
        raise SystemExit("govulncheck produced no JSON report (tool failure) - failing closed")
    return ids


def main() -> int:
    found = reachable_ids(sys.stdin.read())
    allowed = sorted(found & ALLOW.keys())
    blocked = sorted(found - ALLOW.keys())
    for vid in allowed:
        print(f"ALLOWED {vid}: {ALLOW[vid]}")
    for vid in blocked:
        print(f"BLOCKING {vid}")
    stale = sorted(ALLOW.keys() - found)
    for vid in stale:
        print(f"NOTE allowlist entry no longer reachable, remove it: {vid}")
    return 1 if blocked else 0


if __name__ == "__main__":
    sys.exit(main())
