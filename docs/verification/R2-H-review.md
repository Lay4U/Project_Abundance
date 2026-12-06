# R2-H independent security review (AI reviewer, read-only) — commit 3748e18

**What this is:** a review by a separate AI reviewer outside the authoring agents, run read-only on commit 3748e18. It is NOT the independent human security review required before a release; that remains BLOCKED.

Risk level at 3748e18: HIGH. 0 critical, 5 high, 1 medium, 3 low.

| # | Sev | Area | Finding | Fix owner |
|---|---|---|---|---|
| 1 | HIGH | p2p client | `readResponse` accumulates `More=true` frames (IDs/Events/Artifact) without a total cap; a peer can stream ~GBs per 15 s request → OOM | R2-H-A |
| 2 | HIGH | store | `StoreArtifact` writes to CAS before comparing hash; junk stays on disk and bypasses archive budget; needed-artifact list is attacker-chosen | R2-H-A |
| 3 | HIGH | authz | campaign approval by id only; any key can publish `campaign.create` (halts contribution), shadow `task.create` (spends victim API budget), far-future claims, empty-list retraction (retracts everything) | R2-H-B |
| 4 | HIGH | verification | independence is self-declared (operator_id, COI free strings, free keys) → fake "reproduced"; disputes from any key downgrade real results | R2-H-B |
| 5 | HIGH | eval integrity | collective-eval-v1 held-out answers derivable from public prompts; unsalted commitment lets anyone confirm guesses offline | R2-H-D |
| 6 | MED | gossip | all connections are GossipSub direct peers (skip scoring); per-author budget with free authors; full SyncFrom + CAS rehash per announcement under global lock; O(n·m) keysOfSet | R2-H-A |
| 7 | LOW | worker | urllib follows redirects and forwards `Authorization`; loopback check not re-applied | supervisor |
| 8 | LOW | worker | reservation counts characters as tokens | supervisor |
| 9 | LOW | supply chain | pip without `--require-hashes`; semgrep `p/*` unpinned; model pulled by tag; `Ingest` ignores `network_id` | supervisor / R2-H-A |

Checked with no finding: frame-length pre-allocation checks, server-side limits, JCS/event-id/ed25519 checks, CAS hex paths, signature domain separation, local API (loopback, Host allowlist, Origin, constant-time token, no CORS), static site escaping + CSP, worker env allowlist/proxy/scrub, workflow pinning and permissions, held-out file never committed.

Not reviewed in depth: Windows job object / Linux prlimit setup, eval report/score.

Remediation status: see the "Remediation" section appended below as fixes land.

## Remediation — R2-H-A

| # | Finding | Change | Test |
|---|---|---|---|
| 1 | p2p client OOM from endless `More=true` frames | `internal/p2p/wire.go`: `readResponseFor(r, req)` enforces per-kind caps on total bytes, frames and entries (artifact one frame <= MaxFrameBytes; events <= ids requested, <= 128 KiB each; id/artifact lists <= `MaxListEntries`); events not requested, duplicated, or fields foreign to the request kind are refused (`ErrResponseTooLarge`, `ErrUnrequestedData`). `remote.go` uses it. | `TestReadResponseCutsOffEndlessMoreFrames`, `TestReadResponseRefusesUnrequestedEvents` |
| 2 | `StoreArtifact` wrote before hashing; peer-chosen artifact list | `internal/store/index.go`: size cap (`MaxStoreArtifactBytes`, `ErrArtifactTooLarge`) first, SHA-256 verified in memory, only then `cas.Put`; mismatching bytes never reach disk (archive budget now counts only verified bytes written). `internal/sync/sync.go`: per-pull caps `MaxArtifacts` (256) / `MaxArtifactBytes` (64 MiB), remainder reported in `Result.ArtifactsDeferred`. No "wanted campaign" notion exists for artifacts, so the cap is a global per-pull cap. | `TestStoreArtifactMismatchLeavesCASUnchanged`, `TestStoreArtifactSizeCapBeforeHashing`, `TestArtifactPullIsCappedPerSync` |
| 6 | gossip | Only peers in the peer book (`--peer`) or static relays become GossipSub direct peers (`node.go`). Announcement handling checks the index first (held event = no pull), then pulls only the announced id plus a bounded parent chase (4 rounds, 64 events, no artifacts) via `announcedPeer`. New global announcement bucket (`Limits.GlobalAnnouncementsPerSec/Burst`) on top of per-sender. `keysOfSet` rebuilds replaced by set lookups (`subtractSets`). Missing artifacts found by `Index.NeededArtifacts` (CAS presence, no re-hash of the store); `VerifyArtifacts` stays the full scan, so in-place tampering of a local file is no longer auto-repaired by a sync round. Pull slot is a channel semaphore; waiting for it and the exchange share a `MaxPullDuration` (2 min) deadline. | `TestOnlyConfiguredPeersAreDirectGossipPeers`, `TestAnnouncementOfHeldEventStartsNoPull`, `TestAnnouncedPeerIsBounded`, `TestGlobalAnnouncementBudgetAcrossSenders`, `TestPullSlotWaitIsBoundedByDeadline`, `TestSubtractSetsMatchesSubtract`, `TestNeededArtifactsChecksPresenceOnly` |
| 9 | `Ingest` ignored `network_id` | `Index.Ingest` returns `ErrForeignNetwork` (event not stored) when `network_id` differs from `Index.NetworkID()` (default `protocol.DefaultNetworkID`; `p2p.NewNode` sets it from `Config.NetworkID`). Sync records it as a rejection with that reason. | `TestIngestRejectsForeignNetwork` |

## Remediation — R2-H-D (finding 5, eval integrity)

Date 2026-12-06. Files: `internal/eval/campaign.go`, `internal/eval/commitment_test.go`, `campaigns/collective-eval-v1/`.

- Commitment scheme v2 (`salted-v2`): `sha256(nonce || canonical answers)`, nonce of at least 32 random bytes from `crypto/rand` (`CommitHeldout`). The nonce stays in gitignored `private/heldout_answers.jsonl` (first line `{"nonce":"<hex>"}`) and is revealed with the answers. `VerifyCommitment` and `LoadHeldoutAnswers` check v2; v1 commitments are still read and reported as `unsalted (compromised)` (`Campaign.CommitmentScheme`).
- Tests: a fully correct guess cannot be confirmed without the nonce (unsalted, empty and zero-nonce forms all miss); wrong, short or missing nonce and altered answers fail with `ErrCommitment`; nonce differs per commitment; v1 is read and labelled compromised; the committed campaign uses v2 and marks v1 compromised.
- Held-out v1 is marked compromised in `README.md` and `manifest.json` (`status`), and moved to `heldout-v1-compromised/` for history; it is no longer scored. A new held-out split (24 tasks, 8 each of `reading_order`, `reading_count`, `reading_code`; CC0-1.0, written by the author) replaces it inside collective-eval-v1, because no real result existed and dev, arms and metrics are unchanged. `preregistration.json` amendment A1 (2026-12-06) records the change and the reason. Canary handling is unchanged. Dev fixtures were regenerated because the manifest digest changed.
- Limit: the new tasks can be solved by anyone who reads the prompt; the protection is that answers are unpublished and unconfirmable until reveal. The v1 operator answers are kept in `private/` only. After reveal the split is spent.
- Check: all 24 v2 answers and the nonce were searched (case-insensitive substring) in the content of every file from `git ls-files -co --exclude-standard`; 0 matches.

## Verification trust model (R2-H-B)

Status semantics after this change (code: `internal/state/verification.go`, `internal/policy/consent.go`):

- A signature proves who wrote a `verify.report`, not that the verifier is independent. A report counts toward a result's status only if its signing key is on this node's local trust list (`consent set --trust-verifier <key>[=<operator>]`, remove with `--untrust-verifier <key>`). The operator label comes from that list, never from the report's `operator_id`.
- Operator-equality (verifier operator == executor's declared operator), conflict-of-interest exclusion and duplicate-operator collapse still apply, using the local label. A trusted key with no label stays `independence_unconfirmed`.
- Reports from keys not on the list are kept and shown as informational (`untrusted_reports` per task and in the stats). They never raise a status and an untrusted dispute never downgrades one.
- The trust list is empty by default, so a fresh node can show at most `submitted`/`scored`/`independence_unconfirmed`, never `reproduced`, until its operator names verifiers it trusts.
- Authority for campaign events comes from keys: consent approves `{campaign_id, creator_key}`; only the creator's `campaign.create` and `task.create` count; a retraction must name artifacts and come from the creator or the result's author.

## Remediation — R2-H-B

| Finding | Change | Test |
|---|---|---|
| #3 campaign approval by id only | Consent gains `campaign_approvals` (`id` + `creator_key`); `--approve-creator id=key`. Legacy id-only approvals bind at run time to the single `campaign.create` author in the local index and are saved; with several authors the node refuses with a message naming `--approve-creator`. `state.Options.CampaignCreator` limits `campaign.create`/`task.create` to that key. | `contribute/authz_test.go` TestLegacyApprovalBindsOnlyAnUnambiguousCreator; `policy_test.go` TestCampaignApprovalAndVerifierTrustValidation; `cmd` TestConsentTrustFlagsBindCreatorsAndVerifiers |
| #3 foreign `campaign.create` halts contribution | Non-creator and duplicate `campaign.create` are recorded in `View.Ignored`, not an error | `state/authz_test.go` TestForeignCampaignCreateIsIgnoredNotAnError; `contribute/authz_test.go` TestForeignCampaignCreateDoesNotHaltContribution |
| #3 foreign `task.create` shadows the real task | Non-creator `task.create` ignored; `contribute.findTaskCreate` takes only the creator's event | TestForeignTaskCreateDoesNotShadowCreators; TestForeignTaskCreateIsNeverRun |
| #3 empty or foreign retraction | A retraction needs a non-empty artifact list and the creator or the result author as signer; others go to `View.Ignored` | TestRetractionAuthority |
| #3 far-future claim | A claim expires at the earlier of its `expires_at` and created_at + task `max_runtime_seconds` (24 h if absent) + 2 min; a claim dated more than 2 min ahead of now holds nothing | TestFarFutureClaimDoesNotFreezeTask; TestFarFutureClaimDoesNotFreezeContribution |
| #4 self-declared independence | `consent.trusted_verifiers`; `state.Options.TrustedVerifiers`; untrusted reports excluded as `untrusted_verifier` and counted | TestUntrustedVerifiersAreInformational |

Limits: the legacy binding is trust on first use of the local index; an attacker whose `campaign.create` is the only one held at that moment would be bound, so approve with `--approve-creator` for campaigns you have not already synced from a source you trust. Result submission from any key stays allowed. `internal/metrics` derives with an empty trust list, so its counts show no reproductions until it is given one.

## Remediation — supervisor (#7, #8, metrics)

| # | Change | Test |
|---|---|---|
| 7 | `adapters.py`: opener refuses every redirect (`_RefuseRedirects`), so the `Authorization` header never follows a `Location` and the https/loopback checks cannot be bypassed by a redirect | `test_redirects_are_refused_and_the_key_never_follows` (fails before the fix: urllib followed the 302 as a GET to the second server) |
| 8 | reservation counts UTF-8 bytes plus 32 chat-template tokens instead of characters | `test_reservation_counts_utf8_bytes_not_characters` (fails before the fix) |
| 4 (follow-up) | `metrics.ComputeWith(…, Options{TrustedVerifiers})`; the local API dashboard passes the node's consent trust list, so `accepted_unique_results` counts only trusted verification; empty list → 0 | `TestAcceptedCountsOnlyPolicySatisfyingResults` (trusted and empty-list cases) |
| 9 (partial) | pip `--require-hashes`, semgrep rule pinning, model by digest: **not done** (pinned versions remain; see Remaining) | — |

Gates on the integrated tree: `gofmt -l .` empty, `go vet ./...` clean, `go test -count=1 ./...` all ok, `pytest` 62 passed, gosec v2.30.0 `-severity high` exit 0 (one documented G404 exclusion in `internal/eval/stats.go`).

Remaining: hash-pinned pip requirements for CI tools; semgrep local rule copies; Ollama model pinned by digest; independent human security review (still BLOCKED).
