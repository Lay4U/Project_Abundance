# Changelog

All notable changes to this project are recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

No version has been released. There are no tags, no GitHub Releases, and no published binaries. Entries below describe repository state, not installable software. Where a behaviour was tested only in a fixture or loopback scope, the entry says so.

## [Unreleased]

Work for v0.7 round 1 (tasks V07-01 to V07-07 in `tasks/V07_PLAN.md`, base commit `f52afed`). Nothing is committed yet; the changes are in the working tree. Per-task evidence is in `docs/verification/`.

### Added

- **CI workflow** (`.github/workflows/ci.yml`, V07-01): push to `main` and pull requests only; read-only token; no secrets; actions pinned to full commit SHAs; Linux, macOS and Windows test matrix; a separate Linux race job (`CGO_ENABLED=1 go test -race`); a security job for govulncheck and pip-audit, and zizmor on the workflow files. The CI run has not been recorded yet (pending push).
- **Dependabot** configuration for GitHub Actions and Go modules, weekly, without auto-merge (V07-01).
- **Vendored JCS test vectors** from the upstream canonicalization project (Apache-2.0), with a strict decoder test helper and boundary tests for integer range, nesting depth and payload size (V07-01). The production profile remains integer-only, not full RFC 8785.
- **Verification states** for results: `submitted`, `evidence_incomplete`, `scored`, `reproduced`, `independence_unconfirmed`, `disputed`, `retracted` (V07-02).
- **Operator-level independence counting** through a self-declared `operator_id` label; self-verification and same-key re-verification are refused (V07-02, V07-03).
- **Cancellable `contribute stop`** that kills the running worker process tree on Unix and Windows, with a stop request present before start reported rather than silently cleared (V07-03).
- **Budget ledger reservations** taken under a lock before a claim, settled as unknown on timeout or cancel, with UTC day rollover (V07-03).
- **Consent scopes** for external model, evidence publication, relay, archive and resource caps, all defaulting to off or zero (V07-03).
- **Owner-only API key file** check, with a Windows DACL implementation and a Unix mode check (V07-03).
- **Multi-process loopback network lab** (`tests/netlab/`, `scripts/test_network.sh`) covering founder-off, partition, relay-down (direct path only) and archive restore scenarios on 127.0.0.1 (V07-04).
- **Connectivity telemetry** as JSON lines per stage (AutoNAT overall reachability, relay reservation, DCUtR, connection type). Not yet exposed by the CLI (V07-04).
- **Adapter result contract** fields on every worker result: model, provider, timeout, limits, observed cost (null when unknown), output schema version and failure cause (V07-05).
- **Manual participation CLI**: `campaign inspect`, `task export`, `result import` (with explicit confirmation) and `verify` (V07-05).
- **Synthetic evaluation campaign** `campaigns/collective-eval-v1` (48 synthetic tasks, CC0-1.0) with a preregistration, held-out answers kept out of the tree, and `abundance eval run` for paired comparison statistics (V07-06). Fixture results only.
- **Static site artifact copies**: every bundle artifact is copied under its SHA-256 path with a hash and size check, an `artifacts.json` listing, and a size cap (V07-07).
- **Project policy documents**: `SECURITY.md`, `docs/THREAT_MODEL.md`, this changelog, `docs/OPERATOR_ONBOARDING.md`, `docs/RELEASE.md` (design only; no release workflow exists).

### Changed

- **`accepted_unique_results`** now counts only results that reach `reproduced` under the campaign's independence policy. It previously counted any `succeeded` result with a `reproduced` verify report, without an independence check (V07-02). Old events are read and kept; they are not promoted to independent evidence.
- `min_independent_reproductions` is enforced as a campaign policy threshold (default 2). The value in a report payload is informational only (V07-02).
- The worker's `none` results are re-run by `contribute verify` with the timeout the submitted result declared (V07-05).
- Consent loading starts from defaults, so an older consent file keeps the safe default for any field it does not name (V07-03).

### Fixed

- Stop requests were silently cleared when present before a run; they are now reported and consumed (V07-03).
- Windows lock files could fail with "access denied" during a concurrent delete; the ledger lock now retries until its deadline (V07-03).
- Site output no longer omits artifacts: previously only `events.json` and `manifest.json` were served (V07-07).

### Security

- Paid API spend defaults to zero; paid runs need an explicit scope, an approved adapter and a private key file (V07-03).
- Secrets are redacted from worker stderr, errors and results (Go and Python scrubbers, V07-03). Pattern-based; see `docs/THREAT_MODEL.md`.
- Remote task requests containing execution, environment, network or permission fields are refused (V07-03; test coverage at unit level).
- Manual result import refuses secret-shaped text and the campaign canary (V07-05).
- pytest was raised to 9.0.3 after a pip-audit finding (PYSEC-2026-1845) in 9.0.2 (V07-01).

### Known issues

- **Security:** Remediated after V07-01 (2026-12-06): `go.mod` go directive 1.26.6 -> 1.26.11 (closes the 11 standard-library findings); `github.com/gorilla/websocket` v1.5.3 -> v1.5.4-0.20240701034025-d67f41855da4 (closes GO-2026-6278). Re-run of govulncheck v1.1.4 via `scripts/govulncheck_gate.py`: only GO-2024-3218 reachable, allowlisted (no upstream fix); gate exit 0.
- The race detector has not been run locally on the development machine (no C compiler). The first CI run is the evidence.
- An intermittent panic in `internal/p2p` (`basic_host.newStreamHandler`) was seen once in a full run and is not root-caused.
- One transient `disputed` verdict in an `internal/contribute` test during a concurrent full run was not reproduced.
- The Unix key-file and process-group tests were compiled but not executed on the development machine.
- No real model provider has been called. No real operator, network or NAT test has been run.

### Not released

- No release, tag, binary, checksum or signature exists. `JOIN.md` remains **NOT LIVE**.

## [0.1.0-prototype] - 2026-12-05

Prototype baseline from phases P0 to P3 (commit `fd76a1c` and follow-ups up to `f52afed`). Not published as a release.

### Added

- Canonical JSON (integer-only profile), signed events and content-addressed artifact store (P0-a).
- SQLite event index, peer sync and export/import of campaign bundles (P0-b).
- Event state machine derived from events, with the §5.2 event format and test-key isolation (P0-c).
- libp2p transport over QUIC and TCP with Noise, GossipSub announcements, persistent peers and a minimal CLI (P1-a).
- DHT discovery, relay, archive replication and partition tests, all on 127.0.0.1 (P1-b).
- Consent and policy layer, approved fixed executors, a Python worker with `none`, Ollama and OpenAI-compatible adapters, `contribute start`, a deterministic verifier and the first synthetic campaign (P2).
- Local read-only HTTP API bound to loopback, §21 metrics, zip export, a static site, Apache-2.0 licence files and `scripts/check.sh` gate (P3).

### Known limitations

- Prototype only. Tests are in-process or on 127.0.0.1. No independent operator, no multi-network run and no security review.
- The first benchmark returns 0 of 20 with the `none` executor; it is an integration fixture, not a result.
- Acceptance status A01 to A12 was PARTIAL for most rows and PASS for A04, A05, A09 and A10 in its own in-process or loopback scope.
