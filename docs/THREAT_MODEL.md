# Threat model (v0.7 round 1)

Status: working document for the prototype. Written from the verification reports in `docs/verification/` on base commit `f52afed` plus uncommitted v0.7 work. Nothing here is an independent security review, which is BLOCKED under V07-09.

Canonical spec: the v0.7 brief section 12 (`docs/Project_Abundance_v0.7_NEXT_DEVELOPMENT.md`, Korean). The table at the end maps each §12 review scope to the sections below.

## How to read the status column

- **Controls**: what is implemented, with a test or file reference. A control with a test name has been executed on the author's Windows machine unless the verification doc says otherwise.
- **Gaps**: known missing or unverified behaviour. Gaps are listed even when a control exists.
- **Status**: `OPEN` (gap is material and unresolved), `PARTIAL` (control exists but at a narrower scope than the threat), `BLOCKED` (needs an external review, operator, or approval), `ACCEPTED` (residual risk the project has chosen to carry and says so publicly).

Test names are cited from the verification reports. File paths are relative to the repository root.

## Assets and actors (short)

- **Assets**: the operator's machine and files, the operator's paid API key (if any), the operator's budget, the node's signing key, the local event index and content-addressed store (CAS), held-out evaluation answers, and the reputation of published results.
- **Actors**: remote peers (any node on the libp2p network, including malicious ones), model providers and the model outputs they return, publishers of campaign and artifact files, maintainers of dependencies and CI actions, visitors to the static site, and anyone who can reach a local HTTP port on the operator's machine.

---

## 1. Remote peer data (P2P input)

**Trust boundary**: bytes received from any libp2p peer over the sync protocol, GossipSub announcements, and DHT records. Treated as untrusted data, never as instructions.

**Controls**

- Signed events and canonical JSON. `protocol/` verifies signature and hash; limits `MaxPayloadCanonicalBytes = 65536` and `MaxParents = 128`. Tests: `TestVerifyRejectsTamperedSignature`, `TestVerifyRejectsTamperedPayload`, `TestVerifyRejectsPayloadOver64KiB`.
- Wire frame cap. `TestOversizedFrameIsRejected` (raw 4 MiB frame refused), `TestWireCapIsEnforcedOnBothSides` (declared 8 MiB refused before allocation).
- Malformed and unknown requests refused: `TestMalformedAndUnknownRequestsAreRefused`.
- A peer that serves a tampered signature or artifact cannot make the node store it: `TestEvilPeerCannotMakeThisNodeStoreAnInvalidEvent`, `TestSyncRejectsTamperedEventsWithoutStoppingTheRest`, `TestTamperedAndWrongArtifactBytesAreRejected`.
- Replay: `TestSeenDetectsReplay`, `TestDurableReplayDetectionSurvivesRestart`, `TestIngestIsIdempotent`.
- Order independence: state derivation folds over the id-sorted event set; `TestUnverifiedOrDuplicatedEventsNeverMoveAState` and the shuffled-order canonical equality test in `internal/state/verification_test.go` (V07-02).
- Verification independence: results are counted per operator label, self-verification refused (`TestVerifyRefusesTheExecutorsOwnResult`), same-key re-verification refused (`TestVerifyOncePerKey`). See section 2 for the limits of this.
- Local-only peer behaviour: relay and archive are opt-out in consent defaults (`TestDefaultIsZeroCostAndNoContribution`).

**Gaps**

- No per-peer request-rate limit or per-peer byte budget in P2P intake (V07-03 remaining item 2; belongs with the intake code, V07-04 or later). **OPEN**.
- No production strict JSON ingestion that rejects duplicate object names. The duplicate-name check exists only in the JCS test helper `jcsStrictDecode` (V07-01 limitation 4). Values reach `Canonical` as Go maps, so raw peer JSON is not parsed by a strict parser in production. **OPEN** if raw JSON ever enters the protocol.
- Intermittent `internal/p2p` panic in `basic_host.newStreamHandler` (go-libp2p v0.52.0). Not root-caused; full panic text not captured (V07-04 failure 2; V07-06). Availability threat, not yet a confirmed memory-safety issue. **OPEN**.
- Network-level behaviour against real hostile peers, NAT, and relays has not been tested. Loopback only (V07-04). **BLOCKED** (needs real operators).
- Telemetry records peer IDs and remote multiaddrs (V07-04 security notes). Local only, but a privacy-sensitive output. See section 5.

**Status**: PARTIAL.

---

## 2. AI outputs (model and worker results)

**Trust boundary**: text returned by a model (local via Ollama, or a remote OpenAI-compatible endpoint), and text a participant submits manually. Model output is data. It is never executed, never used as a command, and never used to change policy.

**Controls**

- Worker result contract: every result records `model_id`, `provider`, `timeout_s`, `limits`, `observed_cost_micros` (null when any cost is unknown), and a closed `failure_cause` enum. Python tests in `worker/tests/test_result_contract.py` (V07-05).
- Output size cap: a result over the cap yields `OUTPUT_TOO_LARGE`, checked on the file before it is read (`TestWorkerOutputOverTheCapIsRefused`, V07-03).
- Remote task rejection: `ValidateTask` refuses fields that would steer execution (command, shell, env, token, header, endpoint, host, url, tool, permission, interpreter) and payloads over 16 KiB. `TestRemoteTaskCannotAskForEnvironmentToolsPermissionsOrNetwork` (25 field names), `TestOversizedTaskPayloadIsRefused`, `TestRemoteTaskCannotSmuggleACommand`.
- Fixed executors: only approved local executors and their hashes run (`internal/policy/executors.go`; P2).
- Manual import is gated: `abundance result import` validates schema, hashes, license, and refuses secret-shaped text and the campaign canary, and stores nothing without explicit confirmation. `TestImportRejectsBadInputs` (13 rejections), `TestResultImportRefusesWithoutConfirmation` (V07-05).
- Eval leakage checks: canary scanned in every submission file; held-out answer lines scanned; duplicate task across splits rejected. `TestRejections` (13 cases), `TestLeakageCanaryInSubmissionIsRejected` (V07-06).
- Verification of outputs: only deterministic `none` results are re-run and compared byte for byte (`contribute verify`). Non-deterministic output is not verified.

**Gaps**

- Prompts and model inputs are not scrubbed for secrets or personal data; the scrubber covers results and stderr. A08 PARTIAL (STATUS P3). **OPEN**.
- Non-deterministic LLM output has no rescoring path; scoring is only for fixed-answer tasks (V07-02 limitations). **OPEN** for any campaign that uses model-generated answers.
- Model output is not sandboxed beyond size and timeout limits. The worker does not execute model output, but a future executor that does would need its own review. **ACCEPTED** for the current design, which has no such executor.
- Exact-v1 normalization is ASCII-only, so correct answers in other forms count as wrong (V07-06). A correctness limitation, not a security one.
- Secret scrubbing is pattern-based (API key, bearer, e-mail, phone, credential URL, secret query). It is heuristic and can miss unfamiliar formats (V07-05 limitations). **OPEN**.
- No real model call has been made, so provider behaviour, including prompt-injection-style output, has not been observed (V07-05 NOT RUN). **OPEN** until an approved smoke test runs.

**Status**: PARTIAL.

---

## 3. Downloaded files (artifacts, bundles, zip)

**Trust boundary**: artifact bytes fetched from peers, bundle ZIPs imported from disk or the network, and campaign files.

**Controls**

- Content addressing: each artifact is stored at `artifacts/sha256/<hex>` and re-hashed before it is trusted. `TestTamperedAndWrongArtifactBytesAreRejected`; `TestCheckRejectsATamperedBundle`.
- Zip import shape: `UnzipBundle` accepts only `manifest.json`, `events.jsonl`, and `artifacts/<sha256>`, with a 256 MiB per-member cap. `TestUnzipBundleRefusesAnythingThatIsNotABundleMember` (P3). Zip with a `../` member produces no site: `TestBuildAcceptsZipAndRefusesZipWithForeignMember`.
- Static site copy (V07-07): every file is checked before the first write (`export.Check`, hash-format validation, `Lstat` regular-file only, 64 MiB default cap). Tampered bundle or foreign file: refused with no output (`TestBuildWritesNothingForATamperedBundle`, `artifacts_test.go` cases). Path validation rejects `../`, `..\`, absolute paths, uppercase hex, and `text/html` MIME.
- Hash-addressed output filenames only. Output is written to a temp file and renamed.
- Campaign licence: a missing or different licence is rejected at import and eval time (V07-05 `TestImportRejectsBadInputs`; V07-06 rejection list). The campaign ships `PROVENANCE.json` and `LICENSE` files (V07-06).
- JCS test vectors vendored unmodified with upstream licence (V07-01).

**Gaps**

- Symlink refusal test (`TestBuildRefusesSymlinkedArtifact`) is **skipped** on the author's Windows host because it lacks symlink privilege. Not run. **OPEN** until run on Linux CI or a host with privilege.
- Compression-bomb and path-traversal tests for `internal/export/zip.go` were not added in this round (V07-03 remaining item 1). The 256 MiB member cap is a bound, not a ratio check. **OPEN**.
- Memory is not bounded on zip extraction beyond the per-member cap; no total-size cap was verified. **OPEN**.
- Site MIME is fixed to `application/octet-stream` for all artifacts. This is safe but not a content sniffer (V07-07 limitations).
- TOCTOU during copy: a file changed mid-build is caught by re-hash but may leave partial output (V07-07). **ACCEPTED** with that note.
- The whole-bundle cap applies to the bundle zip too, so large legitimate bundles need `--max-file-bytes` (V07-07).

**Status**: PARTIAL.

---

## 4. Supply chain (dependencies, CI, releases)

**Trust boundary**: Go modules, Python packages used by CI, GitHub Actions and their versions, the Go toolchain, and any future release artifact.

**Controls**

- CI permissions: top-level `permissions: contents: read`; no `pull_request_target`; no secrets; no self-hosted runners; `persist-credentials: false` on every checkout; `timeout-minutes` on every job; workflow `concurrency`. See `.github/workflows/ci.yml` and V07-01.
- Actions pinned to full commit SHAs with the release tag as a comment (checkout v7.0.1, setup-go v7.1.0, setup-python v7.1.0).
- `zizmor` (pinned v1.33.1, pedantic) run offline on `.github/workflows`: clean after one fix (V07-01).
- `pip-audit` (pinned 2.10.1) on the CI test requirement: found PYSEC-2026-1845 in pytest 9.0.2; pin moved to 9.0.3, then no known vulnerabilities (V07-01).
- `govulncheck` (pinned v1.1.4) through `scripts/govulncheck_gate.py`, which fails closed on tool failure and blocks any reachable finding not in `scripts/govulncheck_allowlist.json`. The only allowlisted entry is GO-2024-3218 (go-libp2p-kad-dht, no upstream fix; reviewed 2026-12-06).
- Dependabot weekly updates for `github-actions` and `gomod` (`.github/dependabot.yml`, no auto-merge).
- Licence: vendored Apache-2.0 JCS data with upstream licence and NOTICE entry; Go module licences are not audited in full (P3 limitation 8).

**Gaps**

- **govulncheck:** Remediated after V07-01 (2026-12-06): `go.mod` go directive 1.26.6 -> 1.26.11 (closes the 11 standard-library findings); `github.com/gorilla/websocket` v1.5.3 -> v1.5.4-0.20240701034025-d67f41855da4 (closes GO-2026-6278). Re-run of govulncheck v1.1.4 via `scripts/govulncheck_gate.py`: only GO-2024-3218 reachable, allowlisted (no upstream fix); gate exit 0. GO-2024-3218 remains an accepted, documented risk.
- The allowlist entry for GO-2024-3218 is a review decision, not a fix. It expires on any kad-dht release review (allowlist text).
- Race detector runs only in CI (`CGO_ENABLED=1 go test -race`). The first CI run is the evidence and is pending push. **OPEN**.
- Workflow dependency lockfile was documented but not adopted; SHA pins are used instead (V07-01 scope 2). **ACCEPTED** for now.
- No SBOM is generated. No SBOM generation script exists in the repository. The tool choice (cyclonedx-gomod, syft) is a proposal in `docs/RELEASE.md`, not verified. **OPEN**.
- No release signing, checksums, or provenance exist, because no release exists (see `docs/RELEASE.md`, design only). **OPEN** before any release.
- `golang.org/x/sys` is imported directly but listed as indirect in `go.mod`; `go mod tidy` was not run (V07-03). Hygiene only.
- CI results: pending push (V07-01). No CI run URL exists yet.

**Status**: OPEN.

---

## 5. Cost and privacy (local participation)

**Trust boundary**: the operator's money (paid API budget), electricity and bandwidth, local keys, and personal data that might leak through published evidence.

**Controls**

- Defaults are read-only with zero paid budget: contribution off, `daily_api_usd` 0, external model off, publish-evidence off, relay and archive off, caps set (`TestDefaultIsZeroCostAndNoContribution`, `scope_test.go`). An older consent file keeps the safe default for any field it does not name.
- Paid run needs: a positive budget, the `external_model` scope, an approved adapter, an https or loopback endpoint, and a key from env or a private file (`TestPaidAdapterNeedsTheExternalModelScopeAtRunTime`).
- Ledger reservations: worst-case cost reserved under an exclusive lock before a claim. `TestLedgerCapHoldsAcrossConcurrentReservations` (25 concurrent reservations of 100 against 1000 grant exactly 10), `TestLedgerRefusesDuplicateAttemptAndSettlesOnce`, `TestUnknownOutcomeIsNeverRecordedAsZero`, `TestDayRolloverResetsSpendButKeepsOpenReservations`, `TestAbandonedReservationSettlesAsUnknownAfterExpiry`.
- Timeouts and cancel do not re-bill: `TestPaidTimeoutSettlesTheReservationAsUnknown`; Python `test_openai_timeout_keeps_reservation_as_unknown_and_never_retries`.
- Stop: `TestCancelKillsTheWorkerProcessTree`, `TestRuntimeLimitKillsTheWorkerProcessTree`, `TestStopCancelsTheRunningTaskAndRestartSubmitsNothingTwice`. Stop is a file, polled every 200 ms.
- Key handling: key read from env or a key file; the file must be owner-only. Windows DACL check (`TestKeyFileSharedWithOthersIsRefusedOnWindows`, `TestOwnerOnlyKeyFileIsReadOnWindows`). Key goes only into the worker environment; `TestSecretsNeverAppearInWorkerErrors` checks stderr redaction.
- Output scrubbing: Go `scrub.go` and Python `scrub.py` for API keys, bearer tokens, e-mail, credential URLs, secret query parameters (`scrub_test.go`, `worker/tests/test_scrub.py`).
- Public evidence does not contain answers: `TestExportNeverContainsAnswersCanaryOrPrivateFiles`. Held-out answers live only in a gitignored `private/` directory.
- Energy is not claimed: `energy_measured` false and `energy_joules` null. Local zero API cost is reported separately from unmeasured electricity.
- Mandatory founder cost is not measured and is null in metrics (P3 §21 contract).

**Gaps**

- The memory cap is validated, not enforced (no job object or rlimit). **OPEN**.
- Windows tree-kill uses `taskkill /T`, not a job object; a child that detaches can survive (V07-03). **OPEN**.
- Unix key-file permission tests and process-group tests were compiled but **not run** on the author's Windows machine. **OPEN** until Linux CI or a Unix host.
- No OS secure store (Credential Manager, Keychain, libsecret). Keys are a local file or env var. **ACCEPTED** for the prototype.
- Paid adapters have never been run against a real provider. Cost behaviour under real billing is unverified. **OPEN** (V07-05 NOT RUN).
- Operator labels (`operator_id`) are self-declared. They are not identity proof and do not stop Sybil attacks. **ACCEPTED**; the project does not claim Sybil resistance.
- Secret scrubbing is pattern-based; no automatic deletion is promised. Prevention at collection and pre-publication checks are the controls.
- Telemetry (`internal/p2p/telemetry.go`) records peer IDs and remote addresses; not published by default, but not yet tied to a retention rule. **OPEN**.
- Per-task cost of a volunteer's own machine is not measured (V07-05 limitations).

**Status**: PARTIAL.

---

## 6. Local UI and API

**Trust boundary**: the local HTTP API (`abundance api serve`), the static site (`abundance site build`), and any browser visiting either. The API is for the same user on the same machine.

**Controls**

- Loopback-only bind: non-loopback, hostname, port-less and port-0 addresses are refused (`TestNonLoopbackBindIsRefused`, `TestServeRefusesNonLoopbackWithoutListening`).
- Host header check against DNS rebinding: `TestForeignHostHeaderIsRejected`, and only exact bind-address or `localhost:PORT` accepted.
- Origin check: `TestForeignOriginIsRejectedAndSameOriginAccepted`.
- State-changing routes need a local token and return 401 without it, writing nothing: `TestStateChangingRouteRequiresLocalToken`. Method split: `TestWriteRouteRefusesGetAndReadRoutesRefusePost`.
- Token: 32 random bytes written to `<data-dir>/api-token`; the API prints the path, never the token (P3).
- Static site: no script, CSP `default-src 'none'`, all values HTML-escaped (`TestBuildRendersVerifiedBundleWithEscapedValues`). Loopback read test with no credentials; every listed artifact fetched and matched by sha256 (V07-07).
- Unmeasured metrics are null, not zero (`TestMetricsUnmeasuredValuesAreNullNotZero`, `TestMeasuredZeroIsZeroAndRatesAreComputed`).

**Gaps**

- Token file permissions are not enforced on Windows by mode bits; the data-directory ACL is the only protection (P3 limitation 4). **OPEN** on Windows.
- Several API routes from the design are not registered (P3 limitation 1); they return 404 rather than being unsafe. Not a security gap, but the surface must be re-reviewed when added.
- A11 remains PARTIAL for the API: no unauthenticated artifact download test through the API. The static mirror path is tested instead.
- Relay and archive limits in `settings.json` are duplicated with consent scopes and are not unified (V07-03 limitation). **OPEN**.
- No independent review of the serving model. **BLOCKED** (V07-09).

**Status**: PARTIAL.

---

## 7. Public data and publication

**Trust boundary**: anything written to a public event, bundle, site, or campaign file.

**Controls**

- Export refuses overwrite and includes only public inputs, digests, and licence (`abundance task export`, V07-05).
- Licence must match the campaign licence (CC0-1.0 for `collective-eval-v1`); refused otherwise.
- `campaign inspect` never prints the canary value and never reads answers.
- `contribute verify` refuses without `publish_evidence` consent (V07-03).

**Gaps**

- No takedown or retraction limit is publicly documented beyond the `retracted` state in V07-02. Published data cannot be recalled from peers that already synced. Public text must state this limit (see `docs/OPERATOR_ONBOARDING.md`). **OPEN** as a disclosure task.
- Operator identity is self-declared; no real names are collected. **ACCEPTED**.

**Status**: PARTIAL.

---

## Mapping to brief section 12

| §12 review scope | Sections here | Round 1 status |
|---|---|---|
| Remote input: fixed schema, size limits, signature/hash/replay checks, safe parser | 1, 3 | PARTIAL |
| Local execution: allowlist, separate permissions, working-directory limits, stop and budget caps | 2, 5 | PARTIAL |
| API: loopback bind, Host/Origin, token on state-changing routes, CSRF and DNS rebinding tests | 6 | PARTIAL |
| Data publication: PII and credential and licence blocks, evidence integrity, withdrawal limits | 2, 5, 7 | PARTIAL |
| P2P: connection, memory, storage, bandwidth limits, offline and partition recovery | 1, 3 | OPEN |
| Supply chain: lockfile, licence audit, SBOM, checksums, reviewed signatures, provenance | 4 | OPEN |
| Update: user approval, verified distribution, rollback, no automatic privilege expansion | 4 | OPEN (no release exists) |
| Independent review | all | BLOCKED |

## Residual risks the project accepts publicly

1. The prototype is not safe against a determined adversarial public network. Loopback and fixture tests do not establish that.
2. Operator labels do not prevent Sybil attacks.
3. Pattern-based secret scrubbing can miss secrets.
4. Model providers may return outputs that look valid and are wrong. Scoring is only as good as the fixed scorer.
5. Published evidence cannot be recalled from peers that already synced.
