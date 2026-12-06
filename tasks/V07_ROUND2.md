# v0.7 round 2 — simulations + remaining work

External resources (independent operators, approved paid models, human security review) are unavailable.
Replace them with SIMULATIONS that are labelled as such everywhere (docs, reports, status rows):
"SIMULATED (<method>)" never upgrades a real-world acceptance row to PASS by itself.

| ID | Work | Owner files |
|---|---|---|
| R2-A | export/import hardening: zip bomb (ratio, total, entry count), traversal, symlink, duplicate entries; site MIME/license from manifest | internal/export, internal/site |
| R2-B | p2p: per-peer rate limit + message budget on sync intake, AutoNAT v2 per-address telemetry, `start --telemetry <file>`, `start --allow-private-relay-addrs` (lab only) | internal/p2p, cmd/abundance start flags |
| R2-C | contribute: enforce memory cap (Windows job object, Unix setrlimit/prlimit), process-tree kill via job object on Windows, move run-environment facts (timeout, host info) out of hashed result bytes into unsigned local run metadata with versioned compat, record executor operator_id on result events | internal/contribute, internal/state (verification), worker cli |
| R2-D | CLI `campaign publish`, imported manual results scored by eval harness, eval submissions generator that calls a fixed adapter (no tools) for S1–S4 | cmd/abundance, internal/participate, internal/eval |
| R2-E | SIMULATED network lab: Linux netns + veth + iptables (no-NAT, full-cone-ish, port-restricted, symmetric, double NAT/CGNAT), independent operator processes, relay, DCUtR, per-stage telemetry results table; N1–N7 simulated runs; CI workflow `.github/workflows/netlab.yml` | scripts/netns/, tests/netlab, .github/workflows/netlab.yml |
| R2-F | SIMULATED real-model smoke: CI Ollama + tiny public model, adapter smoke, S1–S4 run on collective-eval-v1 dev split, report labelled "tiny-model smoke, not capability evidence"; `.github/workflows/model-smoke.yml` | .github/workflows/model-smoke.yml, scripts/model_smoke/ |
| R2-G | release dry-run (`.github/workflows/release-dryrun.yml`): build matrix, SHA256SUMS, SBOM, minisign with ephemeral key, offline verify; SAST in CI (gosec, bandit, semgrep) with findings fixed or justified | .github/workflows/release-dryrun.yml, .github/workflows/sast.yml, scripts/release/ |
| R2-H | AI security review pass (separate reviewer, read-only) → fixes | any (after waves) |
| R2-I | Dependabot PRs: root-cause CI failures, merge or close with reason | — |

Waves: 1 = A, B, C. 2 = D, E, F. 3 = G, H, I, docs/STATUS.
