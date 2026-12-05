# v0.7 implementation plan (local scope)

Source backlog: maintainer's v0.7 next-development brief (kept out of git). Baseline: `main` @ f52afed.
Rule: work only inside approved local scope. Items needing real external operators, real paid API
calls, public release, or account changes are recorded as BLOCKED, not faked.

| ID | Scope in this round | Status target |
|---|---|---|
| V07-01 | CI workflow (contents: read, SHA-pinned actions, no secrets, Linux/macOS/Windows matrix, race on Linux w/ CGO), govulncheck, pip-audit, JCS edge tests | PASS locally; CI result after push |
| V07-02 | Verification policy: exclude self/same-key verification, `independence_unconfirmed`, disputed/retracted/evidence_incomplete states, `accepted_unique_results` only counts policy-satisfying results; old-data migration | PASS (fixture scope) |
| V07-03 | Cancellable `contribute stop` (kill running worker + children), timeout test, ledger concurrency/day rollover, unknown cost ≠ 0, secret scrub on stderr/errors, Windows ACL check for key/token files, remote-task rejection fuzz/boundary tests | PASS (local) |
| V07-04 | Local multi-process network test script (N7 partition, N2 founder-off) on loopback; N1/N3/N4/N5/N6 real-world | local PARTIAL; real BLOCKED |
| V07-05 | Adapter result contract (model, provider version, observed cost, failure cause); `campaign inspect`, `task export`, `result import` manual-participation CLI; real model smoke | CLI PASS; real smoke NOT RUN |
| V07-06 | `campaigns/collective-eval-v1` synthetic tasks, eval harness S1–S4 (compare, fixed scorer, paired delta + bootstrap CI, integer units), held-out answers separated, fixture-only report | PASS (fixture-only) |
| V07-07 | Site copies verified artifacts with hash URLs, path/MIME/size checks, download integrity test | PASS |
| V07-08 | Operator onboarding checklist doc; real participants | doc only; participants BLOCKED |
| V07-09 | SECURITY.md, CHANGELOG.md, SBOM generation script, threat-boundary doc; independent review | docs PASS; review BLOCKED |
| V07-10 | release workflow design (manual dispatch, provenance) — not triggered | design only |

Waves (disjoint file ownership to allow parallel work):
1. V07-01 (`.github/`, `protocol/` tests, `scripts/`), V07-02 (`internal/state`, `internal/contribute/verify.go`, `internal/metrics`), V07-07 (`internal/site`)
2. V07-03 (`internal/contribute` worker/ledger/node, `internal/policy`, `worker/`), V07-06 (`internal/eval`, `campaigns/collective-eval-v1`, `worker/` eval scorer only)
3. V07-05 CLI, V07-04 local network script, V07-08/09/10 docs, STATUS + `docs/verification/V07-XX.md`

Each task writes `docs/verification/V07-XX.md` using the brief's report template.

## Methodology review deltas (2026-12-06)

- CI: keep `contents: read`, no `pull_request_target`, no self-hosted runners. Pin actions by full SHA; add workflow dependency lockfile only if the official GitHub docs confirm the feature (otherwise SHA pins only). Add zizmor (Actions static analysis), govulncheck, pip-audit. Race job: Linux, `CGO_ENABLED=1 go test -race`; normal tests with `CGO_ENABLED=0`.
- Release (V07-10 design): use `actions/attest` for provenance; do NOT claim a SLSA level. Also ship checksums + an offline-verifiable signature path (cosign bundle or minisign) because `gh attestation verify` depends on GitHub.
- JCS: vendor cyberphone/json-canonicalization testdata (Apache-2.0); run vectors the integer-only profile accepts, assert rejection for the rest, list each skipped vector with reason.
- Eval (V07-06): R2 = arXiv 2512.08296, 260 configurations, decomposable vs sequential tasks (+80.8% / -70.0%). Primary comparison is compute-matched: S2 (self-consistency/majority vote) vs S3 vs S4 at the same token budget. Pre-register the aggregation rule per arm; report majority-vote and pass@k for S2/S3. Paired bootstrap CI (and McNemar) on per-task outcomes. Canary string + hash-committed held-out answers.
- NAT (V07-04 N5): report per stage — AutoNAT v2 result, relay reservation, DCUtR attempt, direct connection — plus NAT type. Reference baseline ~70% ±7.1% DCUtR success (arXiv 2510.27500); do not assume UDP > TCP.
- Verification (V07-02): quorum counts operators, not keys; independence is a label with recorded evidence; signature count never substitutes.
