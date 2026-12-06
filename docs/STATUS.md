# STATUS — P0-a (protocol canonicalization, signed events, CAS)

> P0-b (SQLite event index, transport-agnostic peer sync, export/import) and P0-c (§5.2 event-format alignment, test-key isolation, `internal/state`) are reported later in this file, after the P0-a report. P0-a limitation 8 ("replay detection is in-memory only … SQLite … is not implemented") is superseded by P0-b and is called out again there. P0-a limitations 6, 7 and 10 (signature scope not covering `network_id`, `created_at` as an int64 unix second, `kind: result.submit`/`retract` instead of the §5.2 spelling, bare-hex ids, `network_id` absent from `Event`), P0-a's exported `TestKeySeed`/`TestKeyPair` and P0-b limitation 5 ("no §6.3 state machine computed from events") are superseded by P0-c and are called out in the P0-c report.

Scope implemented: `tasks/T0a_P0a.md` P0-a. Branch/worktree: the repository root.
Module `github.com/project-abundance/abundance`, Go 1.25 in `go.mod`, **stdlib only** (`go.mod` has no `require` lines, no external deps, no vendor directory).

Everything below was actually run in this working tree. Nothing is claimed that was not executed.

## Environment

```
$ go version
go version go1.25.5 windows/amd64
```

## Files delivered

| Path | Lines | What it is |
|---|---|---|
| `go.mod` | 3 | module + `go 1.25`, no dependencies |
| `protocol/canonical.go` | 379 | RFC 8785 canonical JSON (`Canonical`, `CanonicalBytes`, `SHA256Hex`, `ValidUTF8`, `MaxDepth = 64`) |
| `protocol/event.go` | 305 | `Event`, `CanonicalBody`, `Canonical`, `EventID`, `SignatureInput`, `Sign`, `Verify`, `Seen` replay set, `TestKeySeed`/`TestKeyPair` |
| `internal/store/cas.go` | 203 | content-addressed store (`NewCAS`, `Hash`, `Path`, `Put`, `Get`, `Has`, `Verify`, `Size`) |
| `protocol/testvectors/vectors.json` | — | 4 canonical vectors (input, canonical text, sha256) |
| `protocol/testvectors/signed_event.json` | — | 1 signed event fixture with the TEST-ONLY key |
| `protocol/canonical_test.go` | 283 | tests |
| `protocol/event_test.go` | 580 | tests |
| `protocol/testvectors_test.go` | 342 | vector/fixture generator + vector conformance tests |
| `internal/store/cas_test.go` | 310 | tests |

Key semantics:

- Canonical form: object keys sorted by **UTF-16 code unit** order, no insignificant whitespace, minimal RFC 8785 escaping (quote, reverse solidus, `\b \f \n \r \t`, other C0 controls as lowercase `\u00xx`, lone surrogates as `\udxxx`); U+2028/U+2029/U+00AD/U+FFFF are emitted as literal UTF-8, not escaped.
- `EventID(e) = hex(sha256(canonical(e without signature and event_id)))`; the body always includes `kind, author_key, campaign_id, task_id, parents, created_at, payload` so the hash cannot depend on Go `omitempty` behaviour.
- Signature: hex Ed25519 over `SignatureInput(id) = "abundance/0.3" + 0x00 + event_id` (protocol domain separator). `Sign` refuses an `AuthorKey` that does not match the private key.
- `Verify` rejects: unknown kind, malformed/uppercase hex, missing `campaign_id`/`task_id` (task_id required for every kind except `campaign.create`), non-positive `created_at`, nil payload, more than `MaxParents = 128`, bad or duplicate parent refs, payload whose canonical form exceeds `MaxPayloadCanonicalBytes = 65536`, event-id mismatch, missing/too-large/bad signature.
- Allowed kinds: `campaign.create, task.create, task.claim, result.submit, verify.report, retract`.
- `Seen.Observe` returns `ErrReplayedEvent` for an event id already observed (replay of a fully valid event).
- CAS layout: `<root>/sha256/<first 2 hex chars>/<64 hex chars>`; `Put` writes a temp file + `Sync` + rename and is idempotent; `Get`/`Verify` re-hash the bytes and return `ErrTampered` if the file on disk no longer matches its address; `Path` validates the address so a hostile hash cannot escape the root.

## Commands run and exact output

```
$ gofmt -l .
(no output)
```

```
$ go vet ./...
(no output)
```

```
$ go build ./...
(no output)
```

```
$ go test -count=1 ./...
ok  	github.com/project-abundance/abundance/internal/store	0.328s
ok  	github.com/project-abundance/abundance/protocol	0.306s
```

Timings vary run to run (a later identical run reported `internal/store 0.340s` and `protocol 0.313s`); package results and the pass/skip counts did not change.

Verbose run — 35 PASS, 2 SKIP, 0 FAIL:

```
$ go test -count=1 -v ./...
--- PASS: TestCASPutGetRoundtrip (0.02s)
--- PASS: TestCASPathLayout (0.00s)
--- PASS: TestCASPutIsIdempotent (0.01s)
--- PASS: TestCASDetectsTamperedArtifact (0.01s)
--- PASS: TestCASMissingArtifact (0.00s)
--- PASS: TestCASRejectsInvalidAddresses (0.00s)
--- PASS: TestCASSurvivesReopen (0.00s)
--- PASS: TestHashMatchesCryptoSha256 (0.00s)
PASS
ok  	github.com/project-abundance/abundance/internal/store	0.298s
--- PASS: TestCanonicalKeyOrderUTF16 (0.00s)
--- PASS: TestCanonicalStringEscaping (0.00s)
--- PASS: TestCanonicalLoneSurrogateAndInvalidUTF8 (0.00s)
--- PASS: TestCanonicalNumbers (0.00s)
--- PASS: TestCanonicalFloatErrorNamesTheKey (0.00s)
--- PASS: TestCanonicalShapeAndDepth (0.00s)
--- PASS: TestCanonicalIsIdempotent (0.00s)
--- PASS: TestCanonicalKeepsLargeIntegersExact (0.00s)
--- PASS: TestSHA256HexMatchesCanonical (0.00s)
--- PASS: TestSignVerifyRoundtrip (0.00s)
--- PASS: TestVerifyAcceptsEveryAllowedKind (0.00s)
--- PASS: TestVerifyRejectsUnknownKind (0.00s)
--- PASS: TestVerifyRejectsTamperedPayload (0.00s)
--- PASS: TestVerifyRejectsTamperedSignature (0.00s)
--- PASS: TestVerifyRejectsTamperedIdentityFields (0.00s)
--- PASS: TestSignRejectsAuthorMismatch (0.00s)
--- PASS: TestVerifyRejectsEventsSignedByAnotherKey (0.00s)
--- PASS: TestVerifyRejectsMalformedFields (0.00s)
--- PASS: TestVerifyRejectsPayloadOver64KiB (0.00s)
--- PASS: TestSeenDetectsReplay (0.00s)
--- PASS: TestCanonicalBodyStaysStableAcrossFieldShapes (0.00s)
--- SKIP: TestGenerateCanonicalTestVectors (0.00s)
--- PASS: TestCanonicalTestVectors (0.00s)
--- SKIP: TestGenerateSignedEventFixture (0.00s)
--- PASS: TestSignedEventFixture (0.00s)
PASS
ok  	github.com/project-abundance/abundance/protocol	0.281s
```

The two SKIPs are the regenerators: they skip unless `ABUNDANCE_UPDATE_VECTORS=1`. Coverage run:

```
$ go test -count=1 -cover ./...
ok  	github.com/project-abundance/abundance/internal/store	0.349s	coverage: 78.9% of statements
ok  	github.com/project-abundance/abundance/protocol	0.304s	coverage: 93.1% of statements
```

Test vectors are machine-generated, not hand-written. Re-running the generators left both files byte-identical:

```
$ ABUNDANCE_UPDATE_VECTORS=1 go test -count=1 ./protocol
ok  	github.com/project-abundance/abundance/protocol	0.288s
vectors unchanged
fixture unchanged
```

Signed fixture (TEST ONLY key, seed = 32 bytes of `0x01`):

```
author_key  8a88e3dd7409f195fd52db2d3cba5d72ca6709bf1d94121bf3748801b40f6f5c
event_id    3260ab685dc65875916b7e8a26ccdc3463a65afec019999831222b4557f4815e
signature   3a17d7b7166db1d95cde3170c142c4314b9c626e9b632532a1e05f91f4ec405fc54bc319b02e60c3fa527fc88de45f0d3aca7d02e84f8321bda71009d1972307
```

Not run (so not claimed): `go test -race` — on this machine it fails before running any test with `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`. `git` commands were not used because this directory is not a git repository (`fatal: not a git repository`).

## Known limitations and deliberate deviations

1. **Numbers: integers only (documented deviation from RFC 8785).** RFC 8785 specifies IEEE-754 shortest-round-trip float serialization; this implementation accepts integers exactly and rejects anything else, so event ids are stable across JSON implementations: Go integer types are printed in plain decimal; `json.Number` literals are accepted only when already canonical integers (no leading zeros, fraction or exponent; arbitrary precision is preserved, `"-0"` → `0`); `float32`/`float64` are accepted only when integral and inside the int64 range (`3.0` → `3`, `-0.0` → `0`, `1.5e3` → `1500`). Rejected: non-integral floats (`0.5`, `1.5`, `1500.5`, `-0.5`), NaN, ±Inf and non-canonical literals (`"1.0"`, `"1e3"`, `"01"`, `"+1"`, `""`) with `ErrNonIntegerNumber`; magnitudes beyond int64 (`1e300`, `uint64(math.MaxInt64)+1`) with `ErrNumberOutOfRange`. Nested offenders are reported (the error names the object key). Fractional measurements must therefore be carried as strings or scaled integers in the payload.
2. **Not the full official RFC 8785 vector set.** `protocol/testvectors/vectors.json` contains 4 self-generated vectors (UTF-16 key order, string escaping, integers, nesting/emptiness) plus 1 signed event fixture. The RFC's own number-vector examples are intentionally not reproduced because of limitation 1, and no third-party JCS implementation was cross-checked here.
3. **Only certain Go value shapes are accepted.** `nil`, `bool`, `string`, all Go integer types, `float32`/`float64` (rules above), `json.Number`, `map[string]any`, `[]any`, `[]string`. Any other Go type returns `ErrUnsupportedValue` rather than being reflected/guessed, so two nodes cannot disagree about a value's meaning.
4. **Depth limit.** `MaxDepth = 64`; deeper structures are rejected (`ErrMaxDepth`) instead of risking stack exhaustion on hostile payloads.
5. **Strings: lone surrogates accepted, invalid UTF-8 rejected.** A lone surrogate carried as WTF-8 (`0xED 0xA0 0x80`) or as a CESU-8 surrogate pair is accepted and escaped as `\udxxx` per code unit, so surrogate ordering stays correct. Any other invalid UTF-8 byte sequence makes `Canonical` fail with `ErrInvalidString` (reporting the byte offset) rather than silently substituting U+FFFD. `ValidUTF8` is the validator for externally supplied strings and accepts WTF-8 lone surrogates.
6. **Signature scope.** Signatures cover `ProtocolVersion + 0x00 + event_id` only — not `network_id`, not receipt time, not the transport. `created_at` is a trusted-looking int unix second that a node cannot validate (time is untrustworthy metadata per DEVELOPMENT.md §5.2); no clock-skew or monotonicity check exists yet.
7. **`Verify` is not a validator of policy or graph structure.** It does not check parent existence, DAG acyclicity, kind-specific payload schemas, quota/policy references, or `retract` semantics. Those belong to the store/scheduler layers. Also, the 64 KiB payload cap and `MaxParents` are enforced by `Verify` only: `Sign` will happily produce a signed event that `Verify` then rejects (the over-64-KiB test relies on this).
8. **Replay detection is in-memory only.** `Seen` is a process-local map: it survives nothing across restarts, and a node restart forgets previously observed ids. A durable event index (SQLite, DEVELOPMENT.md §10) is a later task and is **not** implemented.
9. **CAS has no internal locking, quota, GC, or size accounting.** Single-writer per address is made safe by temp-file + rename, and a reader never sees a partial artifact, but there is no mutex, no cross-process lock, no max store size, no pinning/replication bookkeeping (`replication_degraded`), and no content addressing above SHA-256 (no CID/CAR export).
10. **Naming/shape gaps against DEVELOPMENT.md §5.2 that still need a decision:** the spec example shows `kind: "result.submitted"` (implemented as `result.submit` per TASK_P0), `created_at` as a UTC timestamp string (implemented as int64 unix seconds), and `event_id`/parents written as `sha256:<hex>` (implemented as bare lowercase hex, 64 chars). `network_id` is not part of `Event` and is not covered by the signature.
11. **Protocol version is hardcoded** as `abundance/0.3` (`ProtocolVersion`); there is no negotiation, and `Seen` is not yet partitioned per protocol version at the storage layer.
12. **No CLI, server, network, SQLite, blockchain or external dependency code** was added, per TASK_P0 rules. Existing `.md` docs were left untouched except for creating this file.

---

# STATUS — P0-b (SQLite event index, peer sync, export/import)

Scope implemented: `tasks/T0b_P0b.md` P0-b. Working tree: repository root, on top of the P0-a layer (`protocol/`, `internal/store/cas.go`). Prereq was already present and was re-verified, not rewritten.

Everything below was actually run in this working tree. Nothing is claimed that was not executed.

## Environment

```
$ go version
go version go1.25.5 windows/amd64
```

`go.mod` (`go 1.25.0`) pins exactly one direct dependency, as the task rules require:

```
require modernc.org/sqlite v1.59.0
```

`go list -m all` resolves 15 further modules, all of them indirect (`modernc.org/libc v1.75.7`, `modernc.org/mathutil`, `modernc.org/memory`, `golang.org/x/sys v0.47.0`, `github.com/google/uuid`, `github.com/dustin/go-humanize`, `github.com/mattn/go-isatty`, `github.com/ncruces/go-strftime`, `github.com/remyoudompheng/bigfft`, …) pulled by the SQLite port itself. No libp2p, no HTTP client, no central-server client, no vendor directory.

## Files delivered

| Path | Lines | What it is |
|---|---|---|
| `internal/store/index.go` | 1009 | SQLite event index: `OpenIndex` (WAL), `Ingest`, `Rebuild`, `HaveIDs`, `Has`, `MissingIDs`, `Event`, `Events`, `EventsByCampaign`, `Count`, `CountCampaign`, `ParentsOf`, `ChildrenOf`, `MissingParentsOf`, artifact registration/verification, durable `Seen` |
| `internal/sync/sync.go` | 586 | Transport-agnostic anti-entropy sync: `Peer`/`StrictPeer`/`ArtifactPeer`, `Local`/`ArtifactLocal`, `SyncFrom`, `Options`, `Result`, `Rejection`, `StorePeer` adapter |
| `internal/export/export.go` | 771 | Campaign bundle: `Export`, `Check`, `ReadManifest`, `Import`, `Manifest`, `FileEntry`, `Result` |
| `internal/store/index_test.go` | 761 | 20 tests |
| `internal/sync/sync_test.go` | 1001 | 7 tests |
| `internal/export/export_test.go` | 1333 | 12 tests (one with 15 sub-cases) |
| `go.mod` / `go.sum` | 17 / — | `modernc.org/sqlite v1.59.0` pinned |

Unchanged by P0-b: every file listed in the P0-a report (`protocol/*`, `internal/store/cas.go`, and its tests). `docs/STATUS.md` is the only document changed. One stray file, `nul` (a shell redirect typo from an earlier interrupted run), was deleted; the harness `pi_*.log` files were left in place.

## What each layer guarantees

**`internal/store/index.go`**

- Tables follow the DEVELOPMENT.md §10 draft — `events(event_id PK, kind, author_key, campaign_id, task_id, canonical_payload, signature, received_at)`, `event_parents(event_id, parent_id, PRIMARY KEY(event_id,parent_id))`, `artifacts(hash PK, size_bytes, mime, license, path, verified_at)` — with four documented additions the draft cannot express: `events.created_at` (the event id hashes it, so the id must be recomputable from a row), `event_parents.idx` (parent order is part of the event id, a set cannot hold it), `event_artifacts(event_id, hash)` (the draft has no campaign column on `artifacts`, so an export cannot be scoped without it), and `meta(key, value)` for the schema version.
- `Ingest(e)` = `protocol.Verify` + insert. Duplicate id is a **no-op returning `inserted == false` and a nil error**, so repeated gossip rounds are safe; a stored row whose columns differ from the incoming event for the same id is `ErrEventRowConflict`. `received_at` is written locally and is never part of the id or signature.
- `Rebuild(events)` drops and recreates every table inside one transaction and re-verifies every event first, so a failed rebuild leaves the previous index intact; duplicate ids in the input are indexed once (covered for artifact links too).
- WAL is mandatory: `OpenIndex` reads back `PRAGMA journal_mode` and fails if it is not `wal`; it also sets `busy_timeout=10000`, `foreign_keys=ON`, `synchronous=NORMAL`, `MaxOpenConns(4)`, and refuses a `meta.schema_version` that is not `"1"` with `ErrSchemaVersion`.
- Rows are **re-verified on read**: `Event`, `Events` and `EventsByCampaign` recompute the event id from the stored columns (canonical payload is stored as canonical JSON text, decoded with `json.Number` so re-canonicalization is byte-identical) and check the Ed25519 signature. A hand-edited index row surfaces as `ErrStoredEventInvalid`, never as a trusted event.
- Artifacts: `PutArtifact`, `StoreArtifact` (rejects bytes that hash elsewhere, `ErrArtifactHashMismatch`), `RegisterArtifact` (re-hashes the CAS bytes when present), `LinkArtifact`, `Artifact`, `ArtifactBytes`, `HaveArtifacts`, `MissingArtifacts`, `ArtifactsForCampaign`, `VerifyArtifacts`. Payload references are auto-linked for the documented key list `ArtifactPayloadKeys` = `artifact_sha256, artifact_hashes, artifact_manifest, input_sha256, code_sha256, verifier_policy_sha256`.
- `Index.NewSeen()` is the durable replay detector: `Observe` returns `protocol.ErrReplayedEvent` for an id already indexed **across a restart**, which is what P0-a limitation 8 was missing.

**`internal/sync/sync.go`**

- `Peer { Have() []string; Get(ids []string) []protocol.Event }` — nothing in this package knows about sockets, libp2p or HTTP. `StrictPeer` (context + error returning) is used automatically when a peer implements it, so a transport failure is not mistaken for "the peer has nothing"; `ArtifactPeer` optionally serves artifact bytes. `StorePeer` presents a node's own index as a `Peer`.
- `SyncFrom(local, remote)` asks which ids the remote has, requests only the ids local lacks, pages the requests (`DefaultPageSize = 128`, `Options.PageSize`), verifies **every** returned event with `protocol.Verify`, and ingests the valid ones. A tampered event is recorded in `Result.Rejected` with its reason and **the batch continues**; no single bad event can abort a sync. Events the peer advertised but did not return land in `Result.NotServed`.
- Parents are fetched before their children: parent ids that the peer never advertised are chased in later rounds (`DefaultMaxRounds = 8`), ingest is parent-first, and a parent nobody can serve is reported in `Result.MissingParents` while the child is still ingested — that is what makes convergence lossless instead of dropping orphaned children.
- Replays are counted (`Result.Duplicates`), never inserted twice; a peer that re-offers a body it already served is not re-requested (fetched/held/refused sets), which is what stops a hostile peer from looping the sync.
- After the event pull, every artifact the local index references but cannot read from its own CAS is requested, re-hashed by the CAS, and only then stored (`ArtifactsPulled`, `ArtifactsRejected`, `ArtifactsMissing`, `Options.NoArtifacts`).
- `Result` is always returned, even when `SyncFrom` returns an error, so a partial sync is never mistaken for a full one.

**`internal/export/export.go`**

- Bundle layout: `manifest.json` (sha256 + size of every other file, event id list, artifact hash list, optional author key + signature), `events.jsonl` (one canonical JSON event per line, **sorted by event id**), `artifacts/<hash>` (file name is the sha256 of its own bytes). No absolute paths, no local node state, no timestamps, so two nodes holding the same campaign write byte-identical bundles (proved by `TestExportIsByteIdenticalOnTwoPeersThatHoldTheSameCampaign`).
- `Export` re-verifies every event while reading it out of the index and re-hashes every artifact while reading it out of the CAS: a bundle can only contain material this node can currently vouch for, and a campaign whose artifact bytes are missing locally fails with `ErrIncompleteExport` instead of exporting an incomplete claim.
- `manifest.json` is itself verifiable: `digest = hex(sha256(canonical manifest body without digest and signature))`, and when a key is passed, `signature = Ed25519(protocol.SignatureInput(digest))`, i.e. the same `abundance/0.3` domain separation events use.
- `Check(dir)` (no writes) verifies: every listed file present and hashing to its recorded sha256 and size, every present file listed, artifact files hashing to their own names, `events.jsonl` count and id list equal to the manifest, every event canonical on the wire and passing `protocol.Verify`, every event belonging to the declared campaign, and the manifest against its own digest/signature. `Import` = `Check` first, then artifacts (re-hashed by the CAS), then idempotent event ingest, so a tampered bundle is rejected **before anything is written**.

## Acceptance-test mapping (DEVELOPMENT.md §15)

| Gate | Test | What it asserts, in one line |
|---|---|---|
| A01 (+ A02 shape) | `TestThreePeersConvergeAfterPairwiseSync` | 3 in-process peers, each with its own temp SQLite + CAS: A creates campaign+task, B claims+submits, C verifies; 6 directional syncs → identical id sets on all three, artifacts travel with the events; then A is shut down **and its files removed**, B creates a new campaign, B↔C sync, both converge to 6 events |
| A04 | `TestPartitionConvergesWithoutLoss` | B and C each add a competing `task.claim` + `result.submit` while fully disconnected → after two syncs both hold all 6 events, both claims and both results survive, `ChildrenOf(task)` == 2, and a node offline the whole time converges from either side with no missing parents |
| A05 (signatures) | `TestSyncRejectsTamperedEventsWithoutStoppingTheRest` | One hostile batch with payload edit under an untouched id, a flipped signature, and a forged author key: 3 rejections with the exact error reasons, **all 5 valid events still ingested**, tampered bodies indexed nowhere, replaying the batch yields the same 3 rejections + 5 duplicates + 0 new rows |
| A05 (artifacts) | `TestTamperedAndWrongArtifactBytesAreRejected` | Artifact bytes tampered on the peer's disk → events still sync, `ErrTampered` reported, artifact stays visible via `VerifyArtifacts`; bytes offered for an address they do not hash to → `ErrArtifactHashMismatch` and nothing stored; after repair the next sync pulls it |
| A05 (replay) | `TestIngestIsIdempotent`, `TestDurableReplayDetectionSurvivesRestart`, `TestImportAcceptsAReplayedEventLineOnce` | Duplicate id is a no-op, durable `Seen` still reports `ErrReplayedEvent` after a reopen, a bundle listing an event twice is indexed once |
| A06 | `TestExportImportRoundtripOnAFreshPeer`, `TestCheckRejectsATamperedBundle` (15 cases), `TestImportRejectsATamperedEventSignature`, `TestImportRejectsEventsOfAnotherCampaign`, `TestCheckRejectsNonCanonicalOrMalformedEventLines`, `TestExportSignsTheManifestItself`, `TestExportThenSyncThenImportAcrossThreePeers` | Fresh peer imports a bundle → identical event set, signatures/parents/created_at intact, all artifacts readable; the importing node re-exports the identical manifest digest and events file; 15 distinct bundle forgeries (edited/truncated events file, edited/replaced/swapped/deleted artifact, extra file, edited digest / event list / file hash / signature / author key, manifest listing itself, wrong bundle format, edited campaign id) are each refused by **both** `Check` and `Import` with the expected error and leave the importing index at 0 rows |
| — | `TestParentsAreFetchedBeforeChildrenAndMissingParentsAreReported`, `TestSyncUsesPagingAndHonoursOptions`, `TestTransportFailureIsReported`, `TestOpenIndexUsesWALMode`, `TestOpenIndexRejectsUnsupportedSchema`, `TestRebuildRecreatesTheIndex`, `TestParentsKeepTheirAuthoredOrder`, `TestIndexDetectsAModifiedRow`, `TestIndexQueriesAgainstTheSchemaDraft`, … | Parent chase + reported gap, 301 events at `PageSize 37`, outage ≠ empty peer, WAL/schema version, rebuild, parent order, tampered rows, §10 column names |

## Commands run and exact output

```
$ gofmt -l .
(no output)
```

```
$ go vet ./...
(no output)
```

```
$ go build ./...
(no output)
```

```
$ go test -count=1 ./...
ok  	github.com/project-abundance/abundance/internal/export	2.682s
ok  	github.com/project-abundance/abundance/internal/store	0.951s
ok  	github.com/project-abundance/abundance/internal/sync	1.207s
ok  	github.com/project-abundance/abundance/protocol	0.256s
```

Timings vary run to run; package results do not. Repeating the three P0-b packages three times in one run also passes (no order or reuse dependence):

```
$ go test -count=3 ./internal/sync ./internal/export ./internal/store
ok  	github.com/project-abundance/abundance/internal/sync	2.449s
ok  	github.com/project-abundance/abundance/internal/export	6.321s
ok  	github.com/project-abundance/abundance/internal/store	1.698s
```

Verbose run: **70 top-level PASS + 24 sub-case PASS = 94 PASS, 2 SKIP, 0 FAIL** (`--- FAIL` count 0). The 2 SKIPs are the P0-a regenerators, which skip unless `ABUNDANCE_UPDATE_VECTORS=1`.

```
$ go test -count=1 -v ./...   # test names only, per package

internal/store (28 top-level PASS: 20 index + 8 CAS, no sub-cases)
  TestCASPutGetRoundtrip            TestCASPathLayout
  TestCASPutIsIdempotent            TestCASDetectsTamperedArtifact
  TestCASMissingArtifact            TestCASRejectsInvalidAddresses
  TestCASSurvivesReopen             TestHashMatchesCryptoSha256
  TestOpenIndexUsesWALMode          TestOpenIndexRejectsUnsupportedSchema
  TestIngestAndRetrieveEvent        TestIngestIsIdempotent
  TestIngestRejectsTamperedOrInvalidEvents  TestDurableReplayDetectionSurvivesRestart
  TestRebuildRecreatesTheIndex      TestParentsKeepTheirAuthoredOrder
  TestMissingIDsAndHaveIDs          TestIndexDetectsAModifiedRow
  TestEventOmitsUnknownIDs          TestArtifactRegistrationAndCampaignScope
  TestStoreArtifactRejectsWrongBytes  TestIndexWithoutCASReportsErrNoCAS
  TestRebuildAlsoRebuildsArtifactLinks  TestLinkArtifactRequiresAnIndexedEvent
  TestIndexSurvivesReopen           TestEventsByCampaignRejectsAModifiedRow
  TestIndexQueriesAgainstTheSchemaDraft  TestCASPutRejectsTamperedPreexistingFile

internal/sync (7 PASS)
  TestThreePeersConvergeAfterPairwiseSync  TestPartitionConvergesWithoutLoss
  TestSyncRejectsTamperedEventsWithoutStoppingTheRest  TestTamperedAndWrongArtifactBytesAreRejected
  TestParentsAreFetchedBeforeChildrenAndMissingParentsAreReported
  TestSyncUsesPagingAndHonoursOptions      TestTransportFailureIsReported

internal/export (12 top-level PASS; 20 sub-cases: 15 in TestCheckRejectsATamperedBundle, 5 in TestCheckRejectsNonCanonicalOrMalformedEventLines)
  TestExportImportRoundtripOnAFreshPeer  TestExportIsByteIdenticalOnTwoPeersThatHoldTheSameCampaign
  TestExportRequiresTheArtifactBytesLocally  TestExportOfAnUnknownCampaignFails
  TestCheckRejectsATamperedBundle        TestImportRejectsATamperedEventSignature
  TestImportRejectsEventsOfAnotherCampaign  TestImportAcceptsAReplayedEventLineOnce
  TestCheckRejectsNonCanonicalOrMalformedEventLines  TestCheckAndImportWithoutAManifest
  TestExportSignsTheManifestItself       TestExportThenSyncThenImportAcrossThreePeers

protocol (23 top-level PASS + 4 sub-cases, 2 SKIP)  — unchanged from the P0-a report
```

```
$ go test -count=1 -cover ./...
ok  	github.com/project-abundance/abundance/internal/export	2.395s	coverage: 77.9% of statements
ok  	github.com/project-abundance/abundance/internal/store	0.822s	coverage: 76.0% of statements
ok  	github.com/project-abundance/abundance/internal/sync	1.076s	coverage: 82.5% of statements
ok  	github.com/project-abundance/abundance/protocol	0.256s	coverage: 93.1% of statements
```

The P0-a test vectors were regenerated once more and stayed byte-identical (`sha256sum protocol/testvectors/*.json` unchanged before and after):

```
$ ABUNDANCE_UPDATE_VECTORS=1 go test -count=1 -v ./protocol
    testvectors_test.go:124: wrote testvectors/vectors.json with 4 vectors
    testvectors_test.go:273: wrote testvectors/signed_event.json event_id=3260ab685dc65875916b7e8a26ccdc3463a65afec019999831222b4557f4815e
ok  	github.com/project-abundance/abundance/protocol	0.342s
```

Not run (so not claimed): `go test -race` — this machine still fails before running any test with `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`, so concurrent access to one `Index` is not race-verified here. `git` commands were not used; this directory is not a git repository.

## Known limitations and deliberate deviations (P0-b)

1. **No transport exists yet.** `Peer` is a Go interface satisfied in-process (`StorePeer`, test fakes). There is no socket, libp2p, HTTP, mDNS or bootstrap code, no peer discovery, no fan-out scheduling, no retry/backoff, and no relay: A02 is only satisfied in the sense that sync needs nothing but a known peer, and A03 (CGNAT/relay) is untouched.
2. **Only the request side is paged.** `Have()` returns the peer's whole id list in one call, and `HaveIDs` is a full `SELECT … ORDER BY event_id`, so a node with millions of events advertises millions of strings per round. There is no id-list pagination, no bloom/bulk filter, no per-campaign scoping of `Have`, and no delta protocol. `Options.MaxRounds = 8` bounds rounds, not message size.
3. **A05 is not covered for oversized messages.** Tampering, wrong-hash artifacts and replay are covered; "large malicious message" is only bounded indirectly (`MaxPayloadCanonicalBytes = 65536` and `MaxParents = 128` inside `protocol.Verify`, plus `MaxPlaceholderChunk = 200` for local lookups). There is no transport-level message cap, no per-peer byte budget, and no decompression/parse hardening because there is no wire format yet.
4. **Sync is a one-way pull from one peer.** `SyncFrom` never pushes local events to the remote; convergence in the tests comes from calling it in both directions. Multi-peer fan-out, gossip scheduling, and "fetch the id this peer could not serve from another peer" are absent: `Result.NotServed` and `Result.MissingParents` report the gap, nothing acts on it.
5. **Parent-first is best-effort by design.** A child whose parent nobody can serve is ingested anyway so a partition does not lose it, which means a local DAG may be temporarily incomplete; `MissingParents` is the only signal. There is no DAG acyclicity or cycle check, no parent-existence gate, no kind-specific payload schema, no §6.3 state machine (`PROPOSED → … → RETRACTED`) computed from events, no claim expiry, no `retract` semantics, and no conflict policy choosing between competing claims — both are kept, as §6.3 requires.
6. **Artifact anti-entropy only knows what the local index already linked.** References are detected from the `ArtifactPayloadKeys` convention or an explicit `LinkArtifact`; a payload key outside that list is invisible to export and to artifact sync. `VerifyArtifacts` treats a registered-but-missing artifact as "needed", which is also how a node that legitimately holds only part of a campaign behaves. There is no `providers(artifact_hash, peer_id, last_seen, retention_until)` table, so "who has this artifact" is answered by asking each peer's whole `HaveArtifacts()` list.
7. **§10 tables not implemented:** `providers`, `attempts`, `local_budget`, `outbox` are absent, so there is no idempotency ledger for paid API calls, no outbox retry state, and no local budget bookkeeping. The schema version is recorded but there is **no migration path** — `OpenIndex` refuses a foreign version instead of upgrading.
8. **Concurrency is DB-level only.** `MaxOpenConns(4)` + `busy_timeout=10000` + WAL mean a reader does not block a writer, but there is no cross-process lock on the CAS, no mutex around `Index`, no per-node sync serialization, and no `-race` verification available on this machine.
9. **WAL sidecar files are node-local state.** `index.db-wal` / `index.db-shm` are neither exported nor part of any archive, and `OpenIndex` deliberately fails rather than falling back to journal mode, so a filesystem that cannot provide WAL cannot host a node.
10. **`Rebuild` is a full rebuild.** It re-verifies and re-indexes everything in one transaction (safe, atomic) but is O(N) with no incremental snapshot recovery, so A07 (restore from an archive after one archive copy is lost) is only partially addressed: `Export`/`Import` move a campaign, not a node's whole store, and a bundle is campaign-scoped (an event of another campaign is refused with `ErrCampaignMismatch`).
11. **Time is still untrusted.** `created_at` is an author-claimed int64 that nothing validates, `received_at` is purely local and never signed, so convergence here is proven as **set equality of event ids**, not as a deterministic ordering or a "who wins" rule. No clock-skew check, no Lamport/vector clock.
12. **A bundle is not itself an address.** `manifest.digest` covers the manifest body and the manifest signature covers that digest, but the bundle as a whole has no address that peers gossip about, there is no archive container (tar/CAR/CID), no chunking for large artifacts, and `Import` trusts only what `Check` proves; `TestCheckAndImportWithoutAManifest` shows the unsigned path, which is weaker (no author attribution).
13. **A partially failing sync returns both a `Result` and an error** (`Result.Error()`), so callers must read the counts to tell "nothing rejected" from "some events refused but the rest landed"; the tests use both signals. There is no per-item retry policy behind that error.
14. **A12 (independent build in a fresh environment) needs module downloads.** There is no vendor directory, so a fresh clone requires network access to the Go module proxy (or a pre-populated module cache) to build `modernc.org/sqlite`.
15. **No CLI yet.** DEVELOPMENT.md §10 lists `campaign create/validate`, `task list/claim/submit`, `status`, `export bundle` as a proposed specification and they remain unimplemented; `Export`/`Import`/`SyncFrom` are library calls, not commands. No central server, no global lock, no real network — as P0-b requires.

---

# STATUS — P0-c (§5.2 event-format alignment, test-key isolation, §6.3 state machine)

Scope implemented: `tasks/T1_P0c.md` P0-c, on top of the P0-a layer (`protocol/`, `internal/store/cas.go`) and the P0-b layer (`internal/store/index.go`, `internal/sync/`, `internal/export/`). All five task items are done. `go.mod` is untouched: still exactly one direct dependency (`modernc.org/sqlite v1.59.0`), and `protocol/` and `internal/state/` still compile against the standard library alone.

Everything below was actually run in this working tree (the repository root). Nothing is claimed that was not executed. The complete transcript of the final gate run is in `logs/T1_P0c_final.log`, and the verbose per-test transcript is in `logs/pi_p0c_verbose.log`. Earlier failed attempts of this same task are recorded in `chain.log` (rounds at 05:24, 06:15, 07:00, 07:55) and `logs/T1_P0c_try*.log`; what they left behind is described under "Cleanup".

## Environment

```
$ go version
go version go1.25.5 windows/amd64
```

```
$ go list -deps ./protocol | grep -v <stdlib>
hash  structs  syscall  path  weak  regexp/syntax  regexp      (all stdlib internals; no third-party module)

$ go list -deps ./internal/state | grep -E "modernc|sqlite"
(no output — internal/state depends on protocol and the stdlib only; it does not link SQLite)
```

`internal/testkeys` is imported from `_test` files only (`protocol/event_test.go`, `protocol/testvectors_test.go`, `internal/state/state_test.go`, `internal/store/index_test.go`); no production file imports it.

## Files delivered

| Path | Lines | What it is / what changed in P0-c |
|---|---|---|
| `protocol/event.go` | 540 | Event format re-aligned to DEVELOPMENT.md §5.2: `CreatedAt string` (UTC RFC 3339, 1 s resolution), `NetworkID` in the signed body, closed kind vocabulary spelled as the documents spell it, `sha256:` id prefix as a protocol constant, `Timestamp`/`ParseTimestamp`, `Ref`/`ValidID`/`ContentAddress`/`ArtifactAddress`, `protocol.ArtifactPayloadKeys` (moved out of `internal/store`), `Sign` now running `Validate` before hashing |
| `protocol/event_test.go` | 621 | 12 tests, updated for the string timestamp, the `sha256:` refs and the `Sign`-side limit checks; keys now come from `internal/testkeys` |
| `protocol/testvectors_test.go` | 345 | Generator + conformance tests for the canonical vectors and the signed event fixture; fixtures regenerated with `ABUNDANCE_UPDATE_VECTORS=1` |
| `protocol/testvectors/vectors.json` | 91 | 4 canonical vectors, re-generated: `a9e35757…f2946e`, `460abc39…ec1f3a`, `eeb0edbb…9dd63557`, `8a9af85e…699b38` |
| `protocol/testvectors/signed_event.json` | 34 | Re-generated §5.2-shaped fixture: `kind: result.submitted`, `network_id: abundance-public-v1`, `created_at: "2025-12-05T00:00:00Z"`, every id and the `artifact_manifest` reference written as `sha256:<hex>`; `event_id = sha256:b552f0a823f3ec4cd3d4130e449f6bccb6454f8659e4abd08e340250bf276524` |
| `internal/testkeys/testkeys.go` | 49 | **New.** Test-only Ed25519 keys: `Seed` (32 × `0x01`), `KeyPair()`, `Deterministic(seed byte)`. Nothing test-only is exported from `protocol` any more |
| `internal/state/state.go` | 802 | **New.** §6.3 task state machine derived purely from an event set: `Derive`, `FromIndex`, `EventSource`, `View`/`Campaign`/`Task`/`Claim`/`Result`/`Report`/`Retraction`, `ViewStats`, `Chain`, `Options` |
| `internal/state/state_test.go` | 826 | **New.** 8 tests, including a 200-trial randomized arrival-order determinism proof |
| `internal/store/index.go` | 1012 | `events` table gains `network_id TEXT NOT NULL` and `created_at TEXT NOT NULL` (was an integer); rows are re-verified with the new field types; artifact-reference detection now uses `protocol.ArtifactPayloadKeys` + `protocol.ArtifactAddress` |
| `internal/store/index_test.go` | 855 | 29 tests: the P0-b suite adapted to string timestamps and `sha256:` refs, plus the new `TestSha256SpelledArtifactReferencesAreIndexed`; `testKey` now delegates to `testkeys.Deterministic` |
| `internal/export/export.go` | 771 | Bundle events are read back with `created_at` as a string and `network_id` restored, so an exported event re-verifies under the §5.2 grammar |
| `internal/export/export_test.go` | 1342 | 12 tests / 20 sub-cases, including a new bundle case: an `events.jsonl` line whose `created_at` is a number instead of a UTC timestamp is refused |
| `internal/sync/sync_test.go` | 1010 | 7 tests, adapted to string timestamps and `sha256:` refs (`sync.go` itself is unchanged) |
| `protocol/canonical.go` | 390 | Canonicalization rules unchanged (UTF-16 code-unit key order, RFC 8785 minimal escaping, integers only, `MaxDepth = 64`); arbitrary-precision integer literals are preserved so a payload decoded back out of the index or out of a bundle re-canonicalizes byte-identically |

Unchanged: `protocol/canonical_test.go` (283), `internal/store/cas.go` (202), `internal/store/cas_test.go` (310), `internal/sync/sync.go` (586), `go.mod`, `go.sum`.

**Cleanup.** `protocol/` also held leftover Go files from an interrupted out-of-scope attempt (a PKIX/TLS fixture bridge). They referenced types that nothing in the tree defines, so `go build ./...` could not compile, and no P0-a/P0-b/P0-c item asks for a PKIX/TLS bridge; they were removed. A stray `nul` file (a Windows shell redirect typo) was deleted again.

## Item 1 — event format aligned with DEVELOPMENT.md §5.2

| §5.2 field | What `protocol` now requires | Where |
|---|---|---|
| `kind` | One of exactly six documented kinds: `campaign.create`, `task.create`, `task.claim`, `result.submitted`, `verify.report`, `artifact.retracted`. P0-a's `result.submit` and `retract` are gone, so a node never has to guess which of two spellings a peer meant; anything else is `ErrKindNotAllowed` | `Kind*` constants + `AllowedKinds`, `KindAllowed` |
| `network_id` | Required, present in the canonical body (so it is inside the event id and inside what the signature covers), and matched against `^[a-z0-9][a-z0-9._-]{0,63}$` — the namespace form `abundance-public-v1` uses (`ErrInvalidNetworkID`) | `Event.NetworkID`, `Validate`, `networkIDPattern` |
| `campaign_id`, `task_id`, `parents`, `event_id` | `sha256:` + 64 lowercase hex, i.e. written exactly as §5.2 writes `"sha256:<campaign-manifest>"`. `task_id` is required for every kind except `campaign.create` | `IDPrefix`, `Ref`, `ValidID`, `ErrInvalidRef` |
| `author_key` | 64 lowercase hex (bare Ed25519 public key, no prefix — §5.2 shows it without one) | `IsLowerHex`, `ErrInvalidHex` |
| `created_at` | **A string, not an int64**: `YYYY-MM-DDTHH:MM:SSZ` in UTC with 1 second resolution. `+09:00` offsets, fractional seconds, `T12:00:00` without `Z`, and pre-1970 instants are refused with `ErrInvalidTimestamp` | `Timestamp`, `ParseTimestamp`, `timestampPattern` |
| `payload` | Open body, canonicalized, ≤ 64 KiB canonicalized; artifact references are recognized under the six documented keys in **either** spelling — `sha256:<hex>` (§5.2) or bare hex (CAS address) — and are normalized to bare hex | `MaxPayloadCanonicalBytes`, `protocol.ArtifactPayloadKeys`, `ArtifactAddress` |
| `event_id`, `signature` | `event_id = sha256:` + hex(sha256(canonical body without `event_id`/`signature`)); signature is hex Ed25519 over `"abundance/0.3" + 0x00 + event_id` | `EventID`, `SignatureInput`, `Sign`, `Verify` |

The reference fixture is now the §5.2 example in shape and vocabulary (`result.submitted` with `attempt_id`, `status: failed`, `failure_code: TIMEOUT`, `artifact_manifest` written as a `sha256:` reference), and `TestSignedEventFixture` re-derives its id and signature from scratch instead of trusting the file.

Callers updated in the same pass: `internal/store` (`network_id`/`created_at` columns, re-verification on read), `internal/export` (bundle line → event, manifest validation of `sha256:` ids), `internal/sync` tests, and every test that previously wrote a bare-hex campaign/task id or a Unix-integer `created_at`.

One deliberate choice: `sha256:` is **not** added to `author_key`, and the CAS still stores artifacts under bare hex filenames. Prefixing ids and not keys or CAS paths keeps §5.2's two spellings (`"sha256:<manifest>"` in an event, `artifacts/<hex>` in a bundle) exactly as the document writes them, and `ArtifactAddress` is the single place that translates between them.

## Item 2 — test keys are no longer exported from production code

`protocol.TestKeySeed` / `protocol.TestKeyPair` are deleted; `grep -rn TestKeyPair --include=*.go .` returns nothing. The fixed keys live in `internal/testkeys` (49 lines), documented as TEST ONLY, with the seed published in `protocol/testvectors/signed_event.json` (`key_seed_hex = 01…01`, `author_key = 8a88e3dd…0f6f5c`). `internal/store`, `internal/sync` and `internal/export` production code contain no fixed key at all, and `internal/testkeys` is imported only from `_test` files.

## Item 3 — `Sign` enforces the limits `Verify` enforces

`Sign` copies the event, fills `AuthorKey` from the private key, refuses an `AuthorKey` that does not belong to that key (`ErrAuthorMismatch`), and then runs the **same** `Validate` that `Verify` runs — same `MaxPayloadCanonicalBytes = 65536`, same `MaxParents = 128`, same id/timestamp/kind/payload grammar — before it computes the id or signs anything. `TestVerifyRejectsPayloadOver64KiB` proves both sides: a 70 KiB payload is refused by `Sign` with `ErrPayloadTooLarge`, the same payload pre-signed is refused by `Verify`, a payload of exactly 65 536 canonical bytes signs **and** verifies, and a payload one byte over the limit is refused by both. The cap is measured on the canonical payload object, so the envelope is not counted.

## Item 4 — `internal/state` derives the §6.3 state machine from events

`Derive(campaignID, events, Options)` re-verifies every event with `protocol.Verify` first (a signature that does not check never moves a state), rejects events from another network or another campaign, rejects the same id with two different bodies, then folds the **deduplicated set in event-id order** and reports a `View` whose every list is sorted. `Chain` is spelled exactly as §6.3 spells it:

```
PROPOSED → POLICY_APPROVED → AVAILABLE → CLAIMED → SUBMITTED → REPRODUCED / DISPUTED / FAILED / RETRACTED
```

- A task's state is computed from the whole event set through a precedence order (`RETRACTED` > `DISPUTED` > `REPRODUCED` > `FAILED` > `SUBMITTED` > `CLAIMED` > `AVAILABLE` > `POLICY_APPROVED` > `PROPOSED`), never from the order events happened to arrive in. A retraction outranks everything because §5.3/§11 make retraction an append-only local block, not a vote; a dispute outranks a reproduction because §7 requires `disputed` to stay visible.
- **Concurrent claims are both kept.** `Task.Claims` retains every `task.claim`, `Task.Results` every `result.submitted`, and the view reports `DuplicateExecution` when a task has more than one claim or more than one result — §6.3's "duplicate work is either independent reproduction evidence or a duplicate". There is no "who wins" rule, so a partition cannot destroy the evidence.
- **A claim is an expiring hint, not a lock.** `Claim.ExpiresAt` comes from the payload's `expires_at`; `Options.Now` decides expiry, and a task whose every claim has expired falls back to `AVAILABLE` (or `PROPOSED` when the campaign is not policy-approved). A zero `Options.Now` never expires anything, which is what keeps a pure event-set view reproducible offline.
- The only non-event inputs are explicit: `Options.ApproveCampaign` (this node's §6.1 policy — a nil function approves nothing) and `Options.Now` / `Options.NetworkID`. Nothing is inferred from a peer's payload.
- Determinism is tested, not asserted: `TestDerivedViewIsIndependentOfEventArrivalOrder` builds one campaign flow, derives a reference `View`, canonicalizes it, then re-derives from **200 seeded shuffles** (seed `20251205`), from the fully reversed order, and from the same events delivered with extra duplicate copies — and compares canonical bytes, reporting the first differing byte on failure.
- `FromIndex(ctx, src, campaignID, opts)` runs the same derivation over an `EventSource` (the read-only slice of the index this package needs: `EventsByCampaign`), so `*store.Index` satisfies it without `internal/state` importing SQLite. `TestDeriveFromTheEventIndex` is the round trip through a real index + CAS.
- What a node cannot read stays visible instead of becoming a guess: `Result.Status` normalizes to `succeeded` / `failed` / `unknown`, and a result with an unreadable status is still a submission, so the task remains `SUBMITTED` with `unknown` shown — §6.3 forbids hiding results and costs. `ReproductionThreshold` is read from a report's `min_independent_reproductions`, `IndependentReproductions` counts distinct author keys whose verdict is `reproduced`, and `ReproductionGoalMet` is true only when a threshold was actually named and reached (§7: independence is not proven by key count alone, so this is a goal flag, not a claim of independence).

## Commands run and exact output

```
$ go version
go version go1.25.5 windows/amd64

$ gofmt -w .
(no output)

$ gofmt -l .
(no output)

$ go vet ./...
(no output)

$ go build ./...
(no output)

$ go test -count=1 ./...
ok  	github.com/project-abundance/abundance/internal/export	3.160s
ok  	github.com/project-abundance/abundance/internal/state	0.885s
ok  	github.com/project-abundance/abundance/internal/store	1.037s
ok  	github.com/project-abundance/abundance/internal/sync	1.411s
?   	github.com/project-abundance/abundance/internal/testkeys	[no test files]
ok  	github.com/project-abundance/abundance/protocol	0.315s
```

Regenerating the vectors and the signed fixture, then re-running the whole gate in the same session:

```
$ ABUNDANCE_UPDATE_VECTORS=1 go test -count=1 ./protocol -run 'TestGenerateCanonicalTestVectors|TestGenerateSignedEventFixture' -v
=== RUN   TestGenerateCanonicalTestVectors
    testvectors_test.go:126: wrote testvectors/vectors.json with 4 vectors
--- PASS: TestGenerateCanonicalTestVectors (0.00s)
=== RUN   TestGenerateSignedEventFixture
    testvectors_test.go:276: wrote testvectors/signed_event.json event_id=sha256:b552f0a823f3ec4cd3d4130e449f6bccb6454f8659e4abd08e340250bf276524
--- PASS: TestGenerateSignedEventFixture (0.00s)
PASS
ok  	github.com/project-abundance/abundance/protocol	0.372s

$ gofmt -w . && go vet ./... && go test -count=1 ./...
ok  	github.com/project-abundance/abundance/internal/export	3.004s
ok  	github.com/project-abundance/abundance/internal/state	0.831s
ok  	github.com/project-abundance/abundance/internal/store	0.991s
ok  	github.com/project-abundance/abundance/internal/sync	1.313s
?   	github.com/project-abundance/abundance/internal/testkeys	[no test files]
ok  	github.com/project-abundance/abundance/protocol	0.288s
```

Counts and coverage (verbose transcript: `logs/pi_p0c_verbose.log`):

```
package            top-level PASS   sub-case PASS   SKIP   FAIL
protocol                     23              4        2      0
internal/store               29              0        0      0
internal/sync                 7              0        0      0
internal/export              12             20        0      0
internal/state                8              0        0      0
internal/testkeys             0 (no test files)
TOTAL                        79             24        2      0

$ go test -count=1 -cover ./...
ok  	github.com/project-abundance/abundance/internal/export	2.929s	coverage: 78.1% of statements
ok  	github.com/project-abundance/abundance/internal/state	0.917s	coverage: 90.5% of statements
ok  	github.com/project-abundance/abundance/internal/store	1.113s	coverage: 76.1% of statements
ok  	github.com/project-abundance/abundance/internal/sync	1.440s	coverage: 82.5% of statements
	github.com/project-abundance/abundance/internal/testkeys		coverage: 0.0% of statements
ok  	github.com/project-abundance/abundance/protocol	0.345s	coverage: 86.7% of statements
```

The two SKIPs are intentional and only in generator mode: `TestGenerateCanonicalTestVectors` and `TestGenerateSignedEventFixture` skip unless `ABUNDANCE_UPDATE_VECTORS=1` is set, so fixtures are never rewritten by an ordinary test run. `TestCanonicalTestVectors` (4 sub-cases) and `TestSignedEventFixture` always verify them.

Repeat runs, to show nothing depends on ordering or leftover state:

```
$ go test -count=3 ./protocol ./internal/store ./internal/sync ./internal/export ./internal/state
ok  	github.com/project-abundance/abundance/protocol	0.398s
ok  	github.com/project-abundance/abundance/internal/store	1.596s
ok  	github.com/project-abundance/abundance/internal/sync	2.607s
ok  	github.com/project-abundance/abundance/internal/export	7.210s
ok  	github.com/project-abundance/abundance/internal/state	1.448s
```

`pytest` is on this machine but the repository contains no Python sources (`find . -name '*.py'` returns nothing), so there is no Python gate to run.

No existing test was weakened or deleted: every P0-a and P0-b test name is still present and still asserts the same property. Where §5.2 forced a change, the assertion got **stronger**, not looser:

| Test | Change | Why it is not a weakening |
|---|---|---|
| `protocol/event_test.go` payload-limit test | now asserts `Sign` refuses 70 KiB **and** `MaxPayloadCanonicalBytes + 1`, that exactly-at-limit signs and verifies, and that `Verify` refuses the pre-signed oversizes | adds the `Sign`-side half of the same rule (task item 3) |
| `internal/export` malformed-line sub-cases | adds a case where an `events.jsonl` line writes `created_at` as a number instead of a UTC timestamp (the former string spelling is now the valid one) | the other 19 sub-cases are untouched, and the new case tests a rejection the old grammar could not express |
| `internal/store/index_test.go` campaign/task ids | `refOf(...)` = `protocol.Ref(hashOf(...))` instead of bare hex | every id in the store tests now travels in the §5.2 spelling, so the store is tested against the real grammar |
| `internal/store` `testKey` | delegates to `testkeys.Deterministic(seed)` | same 32-byte repeated-seed construction, one implementation instead of two |

New tests added by P0-c: `TestSha256SpelledArtifactReferencesAreIndexed` (a payload written as `artifact_sha256: "sha256:<hex>"` and a mixed `artifact_hashes` list — one prefixed, one bare — must link the **same** CAS addresses, and the two artifacts nobody stored must be reported missing) and the eight `internal/state` tests: `TestDeriveFollowsTheDocumentedChain`, `TestDeriveReportsTheDocumentedStates`, `TestConcurrentClaimsAndDuplicateResultsAreKept`, `TestDerivedViewIsIndependentOfEventArrivalOrder`, `TestClaimExpiryIsAHintNotALock`, `TestDeriveRefusesEventsItCannotTrust`, `TestTaskWithoutTaskCreateIsReportedNotInvented`, `TestDeriveFromTheEventIndex`.

## Known limitations and deliberate deviations (P0-c)

1. **The kind vocabulary is closed.** Only the six documented kinds verify. A peer that invents `result.submitted.v2` or revives `retract` is rejected with `ErrKindNotAllowed`, which is the safe direction but means a vocabulary change is a protocol-version change, not a rollout.
2. **`POLICY_APPROVED` is a local, campaign-level decision, not an event.** §6.1 makes policy approval a node's own call, so `Options.ApproveCampaign` supplies it and there is no `policy.approve` event kind to gossip. It is reported on the campaign (`View.Campaign.State = POLICY_APPROVED`, `View.Campaign.Approved`); a task of an approved campaign that nobody has claimed is already `AVAILABLE`, so the chain's `PROPOSED → POLICY_APPROVED → AVAILABLE` step is modelled as one campaign fact rather than three per-task states. Two nodes can therefore legitimately report different states for the same task, exactly as §6.3 intends ("this state is a view each node computes from its event set, not a DB state with immediate global consistency") — but it also means an approval decision is not yet auditable from the event log.
3. **Claim expiry depends on the local clock.** `Claim.Expired` is computed against `Options.Now`, so two nodes with different clocks can disagree about whether a claim is still live. `created_at` is still author-claimed and is validated for **format** only: no clock-skew bound, no monotonicity or causality check against a parent's `created_at`, no Lamport/vector clock. Ordering used for determinism is event-id order, which is a tie-break, not a causal order.
4. **A retraction is not enforced at the store layer yet.** `internal/state` reports `RETRACTED` and `Retractions`, and §5.3's "local blocking policy" is where the block belongs, but `internal/store` still serves a retracted artifact's bytes and `internal/export` still exports it. Blocking, and the "safe corrected version" pointer, are unwritten.
5. **Only the states the event vocabulary can express are derived.** There is no `task.cancel`, `task.reopen`, `policy.approve` or `replication.*` kind, so a task cannot move backwards except through a dispute or a retraction. `REPRODUCED` is reached when any report carries a `reproduced` verdict — `IndependentReproductions` and `ReproductionGoalMet` report the §7 independence question separately and do not gate the state. `DuplicateExecution` is a count-based signal (≥ 2 claim author keys or ≥ 2 results), not an independence judgement.
6. **Payload interpretation is a fixed vocabulary, not a schema.** `status`/`verdict` normalization maps the documented spellings and everything else becomes `unknown`; `expires_at`, `worker_key` and `min_independent_reproductions` are read by name. Fields the documents show in a payload but the derivation does not read — `cost_micro_usd`, `tokens_used`, `duration_ms`, `failure_code` — stay inside the event and are never surfaced in the view, so a peer that writes `expiresAt` instead of `expires_at` silently produces an unexpiring claim and a peer that omits `worker_key` produces a claim with no worker.
7. **`network_id` is validated, not namespaced.** The grammar check accepts any `abundance-public-v1`-shaped namespace and the index stores whatever a valid event claims, so one index can hold rows from several networks; only `internal/state` refuses a mixed view (`ErrNetworkMismatch`). Campaign/task queries are not filtered by `network_id`, and there is no local "which networks does this node serve" policy.
8. **The state view is computed, never cached.** `Derive` re-reads and re-verifies the whole campaign event set per call (O(N) signature checks), there is no materialized task-state table, no incremental update, no subscription, and no CLI surface yet: DEVELOPMENT.md §10's `status` and `task list` commands are still unimplemented, `Derive`/`FromIndex` are library calls.
9. **§6.3's cost and idempotency bookkeeping is absent.** The view keeps what a node cannot read visible (`Result.Status = unknown`, so a result is never hidden), but it holds no cost figure at all: the `attempts`, `local_budget` and `outbox` tables of §10 are unimplemented, so there is no idempotency ledger for paid API calls, no place to record an `unknown` cost, and nothing that prevents a repeat paid call after an unclear provider response.
10. **`Derive` requires a campaign.create root.** A campaign whose root event nobody can serve cannot be derived (`ErrNoCampaignCreate`) rather than derived partially, even though `internal/sync` deliberately ingests children whose parents are missing (P0-b limitation 5). Closing that gap needs the parent chase to finish first, or a view that tolerates a missing root.
11. **Still no `-race` evidence.** `go test -race` on this toolchain reports `-race requires cgo; enable cgo by setting CGO_ENABLED=1`, and enabling cgo would pull a C toolchain into the build that `modernc.org/sqlite` deliberately avoids. Concurrency claims in `internal/state` therefore rest on it being a pure function of an event set plus the `count=3` repeat runs, not on a race detector run.
12. **Superseded earlier limitations, explicitly.** P0-a limitation 10 ("Naming/shape gaps against DEVELOPMENT.md §5.2 … `result.submitted` implemented as `result.submit`, `created_at` as int64 unix seconds, ids as bare hex, `network_id` not part of `Event`") is closed: the vocabulary, the timestamp type, the `sha256:` ids and `network_id` are now §5.2's, and `network_id` is inside the signed body, which also closes the half of P0-a limitation 6 that said the signature covers neither `network_id` nor the namespace. P0-a limitation 7 ("`Sign` will happily produce a signed event that `Verify` then rejects") is closed by item 3 above. P0-b limitation 5 ("no §6.3 state machine … no claim expiry … no conflict policy — both are kept") and limitation 11 ("`created_at` is an author-claimed int64 that nothing validates") are closed by this step; the remaining half of limitation 11 — clock skew and causal ordering — is limitation 3 above.
---

# STATUS — P1-a (libp2p transport: QUIC/TCP + Noise, GossipSub announcements, persistent peers, minimal CLI)

Scope implemented: `tasks/T2_P1a.md` P1-a, on top of the P0-a/P0-b/P0-c layers. All six task items are done: an `internal/p2p` package (pinned go-libp2p v0.52.0 + go-libp2p-pubsub v0.19.0), a persisted Ed25519 node identity, QUIC and TCP transports with Noise, `internal/sync`'s `Peer`/`StrictPeer`/`ArtifactPeer` interfaces carried over the stream protocol `/abundance/sync/1.0.0` (varint length-prefixed JSON, hard 1 MiB frame cap, per-request id-list paging), a GossipSub topic per campaign that announces new event ids and triggers a `SyncFrom` pull, manual peer add by multiaddr with a persisted peer file and exponential-backoff reconnect, and `cmd/abundance` with `init`, `start --listen <addr> --peer <multiaddr>` and `status`.

No test was weakened or deleted. Every pre-existing package suite still runs and passes unchanged: `protocol` (23 + 4 sub-cases, 2 skipped), `internal/store` (29), `internal/state` (8), `internal/sync` (7), `internal/export` (12 + 20 sub-cases). The only file outside `internal/p2p` and `cmd/abundance` that P1-a touched is `internal/store/index.go` (1012 → 1021 lines), described under "Store concurrency" below.

Everything below was actually run in this working tree (the repository root). The full gate transcript is `logs/T2_P1a_final.log`, the verbose per-test transcript of the same run is `logs/T2_P1a_verbose.log`, and the three-node CLI transcript is `logs/T2_P1a_cli.log`. `logs/T2_P1a_try1.log … try5.log` are harness-side Pi-runner attempts that produced one line or no output; they are not results of this implementation.

## Environment

```
$ go version
go version go1.26.6 windows/amd64
```

```
$ sed -n '5,10p' go.mod
require (
	github.com/libp2p/go-libp2p v0.52.0
	github.com/libp2p/go-libp2p-pubsub v0.19.0
	github.com/multiformats/go-multiaddr v0.16.1
	modernc.org/sqlite v1.59.0
)
```

Those three libp2p/multiaddr versions are exact pins, listed as direct requires after `go mod tidy` (before tidy they were the same versions, mis-labelled `// indirect`). `go mod tidy` pulled no other new direct dependency. There is no Python in this tree (`find . -name '*.py'` → no output), so the task's "pytest if Python exists" clause does not apply.

## Files delivered

| Path | Lines | What it is |
|---|---|---|
| `internal/p2p/identity.go` | 200 | Ed25519 node identity: `NewIdentity`, `LoadIdentity`, `LoadOrCreateIdentity`, `Save`. The key file is a PEM block typed `ABUNDANCE ED25519 PRIVATE KEY` holding the base64 Ed25519 private key, written 0600 through a temp file + rename so a crash cannot leave a half-written key that parses as a different node. One key is both the libp2p host key (hence the peer ID) and the §5.1 author key (`AuthorKey` = hex public key written into `Event.AuthorKey`); `SignEvent` signs with it. A key file that other users can read is reported, not silently accepted (`Warning()`) |
| `internal/p2p/wire.go` | 363 | The framing of `/abundance/sync/1.0.0`: uvarint length prefix + one JSON frame. `MaxFrameBytes = 1 << 20` is checked against the **declared** length before any allocation, and again against the bytes actually read; `MaxIDsPerRequest = 256` bounds one id list; long id/artifact lists are answered as a sequence of chunk frames with a `more` flag. `Request` kinds: `have`, `get`, `have_artifacts`, `get_artifact`. Errors: `ErrFrameTooLarge`, `ErrMalformedFrame`, `ErrProtocolViolation`, `ErrPeerRefused` |
| `internal/p2p/peers.go` | 340 | `PeerBook`: known peers in `peers.json` (`{"version":1,"peers":[{"id":…,"addrs":[…]}]}`), validated on load and on add (transport address only; the `/p2p/<peer id>` part is what authenticates it), self-peer rejected, atomic save (temp + rename), `retryTable` giving each peer its own exponential backoff clock (500 ms → 30 s ceiling) |
| `internal/p2p/transports.go` | 105 | libp2p host options from the listen addresses: QUIC (quic-v1) and/or TCP as requested, Noise encryption, a connection manager that keeps known peers tagged, no DHT, no relay, no NAT traversal yet |
| `internal/p2p/node.go` | 710 | `Node`: host lifecycle (`Start`/`Close`), the `/abundance/sync/1.0.0` stream handler, the announcement path, the ingest path, `SyncPeer`, `AddPeer` (saves **before** dialling, so a failed dial leaves a peer to retry), the reconnect loop, the periodic sync loop, `Events`/`AnnounceEvent`, and a `pullMu` that serialises every pull on one node |
| `internal/p2p/gossip.go` | 373 | GossipSub per node: topic `/abundance/<network_id>/<campaign_id>/events` (network id is part of the name so two networks on one transport never share a topic; the campaign id is validated before it becomes a topic name), announcements carry event ids + metadata only, max message size = `MaxFrameBytes`, and an incoming announcement triggers a `SyncFrom` pull from the announcing peer |
| `internal/p2p/serve.go` | 186 | The server side of one stream: answers `have` (optionally filtered), `get`, `have_artifacts`, `get_artifact` against the local `store.Index`/CAS, caps each frame at 1 MiB, rejects a request whose id list is over `MaxIDsPerRequest`, and never serves an artifact whose address is not registered in the index |
| `internal/p2p/remote.go` | 209 | The client side: `Remote` implements `sync.Peer`, `sync.StrictPeer` and `sync.ArtifactPeer` over one reused libp2p stream, so `sync.SyncFrom` runs unchanged against a real peer; requests are paged at `MaxIDsPerRequest`, every request has its own deadline (`DefaultRequestTimeout = 15 s`) |
| `internal/p2p/p2p_test.go` | 1502 | 15 tests, 127.0.0.1 only, up to three hosts in one process plus a hand-written "evil peer" host and a raw-frame client |
| `cmd/abundance/main.go` | 411 | `init`, `start`, `status` (DEVELOPMENT.md §10) over `internal/p2p` + `internal/store`; signals (SIGINT/SIGTERM) shut the node down through `Node.Close` |
| `cmd/abundance/main_test.go` | 308 | 5 tests driving the CLI as a CLI (argv in, captured stdout/stderr out), including two real nodes started from `start` |
| `internal/store/index.go` | 1021 | **Changed.** SQLite pragmas moved into the DSN (see "Store concurrency") |

Unchanged: every other P0-a/P0-b/P0-c file, including `internal/sync/sync.go` (586) — the sync algorithm itself was not modified, only given a networked peer.

## Item 1 — identity, transports, and the sync protocol over libp2p streams

| Requirement | Where | How it is enforced |
|---|---|---|
| pin exact versions | `go.mod` | `go-libp2p v0.52.0`, `go-libp2p-pubsub v0.19.0`, `go-multiaddr v0.16.1` |
| Ed25519 node identity persisted to a key file | `identity.go` | `node.key`, PEM type checked on load, peer ID and `AuthorKey` both derived from that one key; `TestNodeIdentityIsPersistedToKeyFile` restarts a node from the file and asserts the same peer ID, the same author key, and that events signed before the restart still verify after it |
| QUIC + TCP, Noise | `transports.go` | transports built from `--listen`; Noise always; `TestQUICOnlyTransportSyncsEvents` syncs 12 events between two QUIC-only nodes |
| implement the existing `sync.Peer` interface | `remote.go` | compile-time assertions in `p2p_test.go` hold `Remote` to `sync.Peer`, `sync.StrictPeer` and `sync.ArtifactPeer`; `SyncFrom` is called with nothing but a `Remote` |
| `/abundance/sync/1.0.0`, length-prefixed JSON | `wire.go`, `node.go`, `serve.go`, `remote.go` | one `ProtocolID` constant; the stream handler is registered on every node |
| hard message cap 1 MiB | `wire.go` | declared length checked before allocation, real length checked after read, both directions: `TestOversizedFrameIsRejected` (raw 4 MiB frame on a real stream) and `TestWireCapIsEnforcedOnBothSides` (a `8 MiB` length prefix must be refused without allocating it) |
| per-request id-list paging | `wire.go`, `serve.go`, `remote.go` | `MaxIDsPerRequest = 256` on both sides; long answers are chunked by real byte count; `TestLargeHaveAnswersAreChunkedAndPaged` syncs 600 events (≈ 4× the cap) and asserts every one arrives |
| reject oversized/malformed frames | `serve.go`, `wire.go` | Garbage bytes, an unknown `kind`, an over-limit id list and an unrequested response sequence each end the stream and are reported: `TestMalformedAndUnknownRequestsAreRefused` |

## Item 2 — GossipSub topic per campaign, announce then pull

`TopicFor(networkID, campaignID)` builds `/abundance/<network_id>/<campaign_id>/events`. A topic is joined once per campaign, and only for campaigns this node actually holds events for. An announcement is a small JSON frame (event id, campaign id, kind, author key, timestamp) published **after** the event is locally committed, so a node never announces what it cannot serve. Receiving an announcement never trusts the announcement: it schedules `SyncPeer(announcing peer)` — the P0-b anti-entropy exchange — which is where the signature, parent-chain and duplicate checks happen. `TestGossipTopicsAreScopedPerNetworkAndCampaign` proves two campaigns on two nodes get two topics, and that a node holding neither campaign joins neither.

Announcements are also sent directly to peers that are not yet in the mesh for that campaign (`advertiseToPeers`), because a peer added by hand, or a peer that has just restarted, is connected but not yet subscribed; without that it would sit connected and silent until some later event happened to reach it.

## Item 3 — manual peer add, persisted peers, reconnect with backoff

`abundance start --peer /ip4/127.0.0.1/tcp/41231/p2p/12D3Koo…` calls `Node.AddPeer`, which parses the multiaddr, refuses a peer that is not self (`TestSelfPeerAndUnknownPeerAreRefused`), saves the record **before** dialling, then dials. An unreachable peer is therefore kept, not dropped: the CLI says so out loud (`… (kept in <path>, retried with backoff)`) and the node keeps running — `TestStartKeepsAnUnreachablePeerAndStillRuns` asserts exactly that, and `TestPeerAddedWhileUnreachableConnectsWhenItAppears` proves a peer that was unreachable at add time is dialled successfully once it appears. `TestKnownPeersPersistAcrossRestart` and `TestPeerBookPersistsAndValidates` cover the file: peers survive a restart, a corrupt or unknown-version file is refused instead of silently emptied, and a stored address that is not a transport address is rejected. The reconnect loop runs on a 2 s watch tick with one exponential backoff clock per peer (500 ms → 30 s ceiling), and syncs each peer that is already connected so anything missed while a link was down is repaired.

## Item 4 — tests on 127.0.0.1, three hosts in one process

15 tests in `internal/p2p/p2p_test.go`; the largest ones run three libp2p hosts in a single test process on `127.0.0.1` (fixed TCP ports obtained by binding and releasing, QUIC on UDP), plus two hosts that are not `Node`s at all: a raw-frame client that writes bytes the framing layer must refuse, and an "evil peer" host that speaks correct framing but serves invalid data.

| Test | What it proves |
|---|---|
| `TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss` | **A01.** An event created on A reaches B **and** C (announcement → pull, and a direct `SyncPeer`), B and C hold the same event set, then A is closed and B and C still exchange a new event created on B |
| `TestPeerRestartReconnectsAndKeepsSyncing` | task item 4. A is closed, B and C keep exchanging, A restarts on the same address, the reconnect loop redials it, and the events A missed while it was down arrive on A |
| `TestKnownPeersPersistAcrossRestart` | item 3. A restarts from `peers.json` + `node.key`; B, restarted too, still pulls the event created while both were down |
| `TestOversizedFrameIsRejected` | **A05.** A raw 4 MiB frame on a real `/abundance/sync/1.0.0` stream is refused, and the server keeps serving other peers afterwards |
| `TestWireCapIsEnforcedOnBothSides` | **A05.** A declared length of 8 MiB is refused before allocation; a frame of exactly `MaxFrameBytes` is accepted and `MaxFrameBytes+1` returns `ErrFrameTooLarge` |
| `TestMalformedAndUnknownRequestsAreRefused` | **A05.** Garbage bytes, an unknown request kind, an over-limit id list, an unrequested response sequence |
| `TestEvilPeerCannotMakeThisNodeStoreAnInvalidEvent` | **A05.** A peer with perfect framing that serves a tampered signature (and a tampered artifact) makes this node reject: the index stays empty and each rejection is reported with its reason |
| `TestLargeHaveAnswersAreChunkedAndPaged` | item 1. 600 events whose total bytes are ≈ 4× the frame cap: the answer is chunked, the request is paged, every event arrives exactly once |
| `TestQUICOnlyTransportSyncsEvents` | item 1. Two QUIC-only nodes exchange 12 events; a QUIC-only node refuses a TCP-only peer instead of half-connecting |
| `TestArtifactsTravelWithEvents` | items 1–2. CAS bytes follow the event: the fetcher gets the artifact the creator registered, a tampered artifact body is refused, and a missing artifact is reported missing instead of guessed |
| `TestNodeIdentityIsPersistedToKeyFile` | item 1. Key-file round trip: same peer ID, same author key, events signed before the restart still verify after it |
| `TestPeerAddedWhileUnreachableConnectsWhenItAppears` | item 3. Backoff retry reaches a peer that was down when it was added |
| `TestSelfPeerAndUnknownPeerAreRefused` | item 3. Adding yourself, and syncing a peer the book never knew, are both refused |
| `TestGossipTopicsAreScopedPerNetworkAndCampaign` | item 2. Topic naming is per network and per campaign; an invalid campaign id is refused before it becomes a topic name |
| `TestPeerBookPersistsAndValidates` | item 3. Peer-file save/load, corrupt file, bad address, version field |

## Item 5 — `cmd/abundance`

`init` creates the §10 data dir (`node.key`, `peers.json`, `index.db`, `cas/`) and prints peer id, author key, network id and each path; it is idempotent — a second `init` on the same directory reports the existing key instead of generating a new one. `start` opens the same directory, starts the node, dials each `--peer`, prints each listen address in the dialable `/…/p2p/<peer id>` form (which is what another node's `--peer` takes), logs `node running` with the local event count, and shuts down on SIGINT/SIGTERM through `Node.Close`. `status` reads the directory without starting a host: identity, key path + mode, index path + event count, CAS path + registered artifact count, and the saved peer list, each peer printed with its peer id re-attached because the file stores only the transport address.

5 CLI tests (`cmd/abundance/main_test.go`) drive the commands as commands — argv in, captured stdout/stderr out — including `TestStartRunsTwoNodesThatExchangePeers`, which starts two real nodes from `start` and asserts that the second one's peer file contains the first one's peer id, and `TestStartKeepsAnUnreachablePeerAndStillRuns`, which points `--peer` at a port nobody listens on.

## Commands run and exact output

Full transcripts: `logs/T2_P1a_final.log` (gate), `logs/T2_P1a_verbose.log` (per-test), `logs/T2_P1a_cli.log` (three-node CLI run).

```
$ gofmt -w . && gofmt -l .
(no output: clean)

$ go vet ./...
(no output: clean)

$ go build ./...
(no output: ok)

$ go test -count=1 -timeout 900s ./...
ok  	github.com/project-abundance/abundance/cmd/abundance	3.820s
ok  	github.com/project-abundance/abundance/internal/export	2.545s
ok  	github.com/project-abundance/abundance/internal/p2p	19.975s
ok  	github.com/project-abundance/abundance/internal/state	0.761s
ok  	github.com/project-abundance/abundance/internal/store	0.793s
ok  	github.com/project-abundance/abundance/internal/sync	1.080s
?   	github.com/project-abundance/abundance/internal/testkeys	[no test files]
ok  	github.com/project-abundance/abundance/protocol	0.290s
```

Test counts read out of `logs/T2_P1a_verbose.log` (the `--- PASS` / `--- SKIP` / `--- FAIL` lines of each package block):

| package | tests | sub-cases | skipped | failures |
|---|---|---|---|---|
| `cmd/abundance` | 5 | 0 | 0 | 0 |
| `internal/export` | 12 | 20 | 0 | 0 |
| `internal/p2p` | 15 | 0 | 0 | 0 |
| `internal/state` | 8 | 0 | 0 | 0 |
| `internal/store` | 29 | 0 | 0 | 0 |
| `internal/sync` | 7 | 0 | 0 | 0 |
| `protocol` | 23 | 4 | 2 | 0 |
| **total** | **99** | **24** | **2** | **0** |

```
$ go test -count=1 -cover ./...
ok  	github.com/project-abundance/abundance/cmd/abundance	3.894s	coverage: 80.0% of statements
ok  	github.com/project-abundance/abundance/internal/export	2.817s	coverage: 78.1% of statements
ok  	github.com/project-abundance/abundance/internal/p2p	20.042s	coverage: 76.6% of statements
ok  	github.com/project-abundance/abundance/internal/state	0.883s	coverage: 90.5% of statements
ok  	github.com/project-abundance/abundance/internal/store	0.894s	coverage: 76.1% of statements
ok  	github.com/project-abundance/abundance/internal/sync	1.146s	coverage: 82.5% of statements
	github.com/project-abundance/abundance/internal/testkeys		coverage: 0.0% of statements
ok  	github.com/project-abundance/abundance/protocol	0.370s	coverage: 86.7% of statements

$ go test -count=2 -timeout 900s ./cmd/abundance ./internal/p2p ./internal/store ./internal/sync ./internal/export ./internal/state ./protocol
ok  	github.com/project-abundance/abundance/cmd/abundance	7.642s
ok  	github.com/project-abundance/abundance/internal/p2p	40.563s
ok  	github.com/project-abundance/abundance/internal/store	1.345s
ok  	github.com/project-abundance/abundance/internal/sync	2.115s
ok  	github.com/project-abundance/abundance/internal/export	5.918s
ok  	github.com/project-abundance/abundance/internal/state	1.405s
ok  	github.com/project-abundance/abundance/protocol	0.405s
```

### Real CLI run (three nodes, 127.0.0.1)

From `logs/T2_P1a_cli.log`. A listens on TCP **and** QUIC, B is TCP-only, C is QUIC-only; B and C are started with `--peer` pointing at A.

```
$ go build -o ./abundance-cli.exe ./cmd/abundance

$ ./abundance-cli.exe init --data-dir demo-tmp/nodeA
abundance node at demo-tmp/nodeA
  key     demo-tmp\nodeA\node.key (created, mode 0666)
  peer id 12D3KooWKn1T8aYPrBqtKE4M4cThLgqLpTBgYWzwCoHKDyeSnidy
  author  93fa4846f926760d22c949570a47f12bb8c6ded64daaa62c2cbd7a33440100dc
  network abundance-public-v1
  index   demo-tmp\nodeA\index.db
  cas     demo-tmp\nodeA\cas
  peers   demo-tmp\nodeA\peers.json
  warning key file demo-tmp\nodeA\node.key is readable by others (mode 0666)

start it with:
  abundance start --data-dir demo-tmp/nodeA

$ ./abundance-cli.exe start --data-dir demo-tmp/nodeA \
    --listen /ip4/127.0.0.1/tcp/41341 --listen /ip4/127.0.0.1/udp/41341/quic-v1
peer id 12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5
author  aa40f55781dc24288045a3f56ef21f402989a35ba6a4c9c840346a7de55eaa40
network abundance-public-v1
listen  /ip4/127.0.0.1/tcp/41341/p2p/12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5
listen  /ip4/127.0.0.1/udp/41341/quic-v1/p2p/12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5
time=2026-12-05T15:28:35+09:00 level=INFO msg="node running" peer=12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5 events=0

$ ./abundance-cli.exe start --data-dir demo-tmp/nodeB \
    --listen /ip4/127.0.0.1/tcp/41342 \
    --peer /ip4/127.0.0.1/tcp/41341/p2p/12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5
peer id 12D3KooWAJ85KfAzqqL2r4r92qbYtugymWxB1u7RGtGYn4Y51zjv
author  071c53bd0e04f563e712384e9aa6132006574f3de47afa4110c0c2b38c777d9d
network abundance-public-v1
listen  /ip4/127.0.0.1/tcp/41342/p2p/12D3KooWAJ85KfAzqqL2r4r92qbYtugymWxB1u7RGtGYn4Y51zjv
peer    /ip4/127.0.0.1/tcp/41341/p2p/12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5 -> 12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5

$ ./abundance-cli.exe status --data-dir demo-tmp/nodeB
data dir  demo-tmp/nodeB
key       demo-tmp\nodeB\node.key (mode 0666)
peer id   12D3KooWAJ85KfAzqqL2r4r92qbYtugymWxB1u7RGtGYn4Y51zjv
author    071c53bd0e04f563e712384e9aa6132006574f3de47afa4110c0c2b38c777d9d
index     demo-tmp\nodeB\index.db (0 events)
cas       demo-tmp\nodeB\cas
artifacts 0 addresses registered
peers     1 saved in demo-tmp\nodeB\peers.json
  12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5
    /ip4/127.0.0.1/tcp/41341/p2p/12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5
warning   key file demo-tmp\nodeB\node.key is readable by others (mode 0666)

$ cat demo-tmp/nodeB/peers.json
{
  "version": 1,
  "peers": [
    {
      "id": "12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5",
      "addrs": [
        "/ip4/127.0.0.1/tcp/41341"
      ]
    }
  ]
}

$ ls demo-tmp/nodeA
cas  index.db  index.db-shm  index.db-wal  node.key  peers.json
```

The QUIC-only node C was given A's **TCP** address, could not dial it, said so, and kept the peer (its own transport set has no TCP):

```
peer /ip4/127.0.0.1/tcp/41341/p2p/12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5:
  p2p: dialing 12D3KooWMGxviUTjMX6erzoWWW5eM78nd5RSjUAYVJppywEuJRs5: failed to dial: all dials failed
  * [/ip4/127.0.0.1/tcp/41341] no transport for protocol (kept in demo-tmp\nodeC\peers.json, retried with backoff)
time=2026-12-05T15:28:37+09:00 level=INFO msg="node running" peer=12D3KooWADPbwDe9nYuh5JwqK3rs35ioGnwGVaFaZbHneyQ5AuyB events=0
```

The same refusal with the reason made explicit is the second half of `TestQUICOnlyTransportSyncsEvents`. `demo-tmp/` and the built binary were deleted after the run; the log is what remains.

## Store concurrency (the one pre-existing file P1-a changed)

`internal/store/index.go` now carries its pragmas in the DSN:

```
file:<path>?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)
```

P0-b set them with `Exec` on one connection of the pool. `database/sql` hands out many connections, and one that never saw `busy_timeout` returned `SQLITE_BUSY` as soon as two syncs on the same node wrote at the same moment — which is what three libp2p hosts in one process do. Setting them in the DSN configures every connection the pool opens. All 29 existing `internal/store` tests pass unchanged, and `internal/sync` semantics are untouched. `Node` additionally serialises its own pulls with a `pullMu`, so a gossip-triggered pull and a manual `SyncPeer` cannot interleave writes into the same index.

## Known limitations and deliberate deviations (P1-a)

1. **Gossip is a hint, not a data plane.** An announcement carries ids and metadata only; the bytes always come from a `SyncFrom` pull. That costs an extra round trip per announcement burst but keeps exactly one ingest path, so a malicious announcement cannot inject an unchecked event (`TestEvilPeerCannotMakeThisNodeStoreAnInvalidEvent`). The price: a node that hears about an event but cannot reach the announcer learns nothing until another route appears.
2. **No discovery yet — no DHT, no bootstrap list, no relay, no autonat, no signed peer records.** §4.1's route 1 (manual peer) works, and route 4 (a peer learning another peer's address over a live connection) is partly there via identify. Route 2 (DHT lookup) and route 3 (relay through a third node) do not exist. So **A02** is satisfied in mechanism (sync through known peers, no external service involved) but is not run as a named gate, and **A03 (CGNAT / double-NAT relay, then re-discovery after the relay goes away) is not covered at all.** **A04** (partition plus concurrent claims) is exercised only as "neither side loses an event and the exchange re-runs after the partition"; the §6.3 conflict policy applied *on merge* is still `internal/state`'s unwritten job.
3. **Peer addresses are not learned, only what the operator typed is saved.** `peers.json` stores the transport address of the record that was added. Identify does hand a connected peer the remote's other addresses — A's QUIC address is visible to B while they are connected — but nothing writes them back to the book, so a node restarted from a TCP-only record has lost the QUIC route it once knew. Persisting observed addresses is the next step, and it changes the file's shape, which is why the file carries `version: 1`.
4. **Transports are derived from `--listen`.** A QUIC-only node genuinely cannot dial a TCP address (the node C transcript above) and says so instead of pretending to connect. That is deliberate, but it means a home node that listens QUIC-only must be given peer addresses spelled in QUIC form, and it will not reach a TCP-only peer at all until P1-b adds a transport set that is wider than the listen set.
5. **The key file cannot be 0600 on Windows.** `Save` asks for 0600; NTFS reports 0666 for the created file, so `init` and `status` print `warning key file … is readable by others (mode 0666)` rather than claiming a mode the filesystem will not hold. On a POSIX filesystem the mode applies and no warning is printed. The warning is informational: the node runs, and the file is never made world-**writable**.
6. **One process per data dir is a convention, not a lock.** `start` opens `index.db` and `peers.json` without a lock file, so two `abundance start` runs on one `--data-dir` both write the same index (WAL plus `busy_timeout` makes them slow, not wrong) and neither knows about the other.
7. **`status` is a local read, not a health report.** It dials nobody. It reports identity, key path and mode, saved peers, event count and registered artifact count. Connected-peer count, per-peer last-sync time, gossip mesh size and the §16 replication indicators are not surfaced, and `task list` / `claim` / `result` are still missing, so `internal/state` remains library-only.
8. **Timers, not a scheduler.** Watch interval 2 s, request timeout 15 s, per-peer backoff 500 ms → 30 s, pubsub defaults otherwise. There is no jitter, no per-peer priority, no cap on simultaneous dials, and no deadline shared across a multi-page pull (each page gets its own 15 s). A node with many unreachable peers keeps dialling all of them on a 2 s tick.
9. **No `-race` evidence, same as P0-c.** `go test -race` on this toolchain asks for `CGO_ENABLED=1` and a C toolchain that `modernc.org/sqlite` deliberately avoids. Concurrency correctness here rests on `pullMu` serialization, WAL + `busy_timeout` in the DSN, and the `-count=2` re-run above — the three-host tests are what found the two races this step fixed — not on a race-detector run.
10. **Deliberate reuse instead of a second sync protocol.** `internal/sync/sync.go` (586 lines) is unchanged; `internal/p2p` only supplies a networked `Peer`/`StrictPeer`/`ArtifactPeer`. Anti-entropy, parent chase and duplicate rules are therefore identical whether the peer is an in-memory fake or another machine, at the cost that a transport error and a protocol error are told apart by wrapped message text plus `ErrPeerRefused`, not by a full error taxonomy.
11. **Harness noise left in the tree, and no branch to name.** `logs/T2_P1a_try1.log … try5.log` are runner attempts that produced one line or nothing; `gate.log`, `pi_*.log`, `chain.log` predate this step. This working tree is not a git repository (`git status` → "not a git repository"), so there is no commit or branch: the tree as it stands after the gate run above, plus the three logs named at the top of this section, is the reviewable deliverable.
12. **No multi-network test was run.** Every p2p test binds 127.0.0.1 inside one process. Nothing here has been exercised across two machines, across a real NAT, a LAN, or a relay, and the CLI transcript runs three local processes. The A01 "kill A, B and C keep exchanging" result is therefore a loopback result only.

## P1-b — DHT discovery, relay, archive replication, partition tests

Scope implemented: `tasks/T3_P1b.md`. Built on `internal/p2p` (not rewritten), `internal/sync` and `internal/store`, which are unchanged. Everything here runs on 127.0.0.1 inside one test process. **Real multi-network, NAT, CGNAT and internet relay tests were NOT run.** The loopback results below say nothing about behaviour behind a real NAT, across a real relay, or on two machines.

### What was added

- **Kademlia DHT** (`internal/p2p/discovery.go`). `go-libp2p-kad-dht v0.43.1`, which is the version the module cache resolves against go-libp2p v0.52.0. Protocol prefix `/abundance`, so the node does not join the public IPFS DHT. Server mode. Bootstrap addresses come from `Config.BootstrapPeers`, which the CLI fills from `settings.json` and `start --bootstrap`. Nothing names a founder or bootstrap node in code. Campaign provider records use a SHA-256 key over `networkID` and `campaignID` (`ProvideCampaign`, `CampaignProviders`).
- **Circuit Relay v2 and DCUtR** (`internal/p2p/relay.go`, `transports.go`). The relay client is on and DCUtR hole punching is enabled. `relay enable --max-kbps N` turns on the relay service with a required budget. A node that names static relays holds a reservation on each one and renews it before expiry (`keepReservations`). `RelayAddrs()` returns the circuit addresses a peer can dial.
- **AutoNAT**: libp2p's default client. A relay also enables the AutoNAT service. Reachability is **not measured or gating** in this step. No test asserts an AutoNAT result.
- **Archive and replicas** (`internal/p2p/archive.go`). `archive enable --max-gb N` wraps the index so that artifact bytes beyond the budget are refused (`ErrArchiveFull`). The sync layer is otherwise unchanged. `ReplicaStatus` counts reachable remote holders per referenced artifact. An artifact with zero is "unavailable", which is the A07 "availability insufficient" state.
- **CLI** (`cmd/abundance/settings.go`, `replicas.go`, `main.go`):
  - `abundance relay enable --max-kbps N`
  - `abundance archive enable --max-gb N`
  - `start --bootstrap MULTIADDR` and `start --relay MULTIADDR`
  - `status` prints relay, archive and bootstrap settings, then replica counts and `availability insufficient` or `availability ok`. `status --no-probe` skips the probe.
  - Settings persist in `<data-dir>/settings.json`. The file holds no secrets.
- **Fix**: `OpenPeerBook("")` now returns an in-memory book. `Config.PeerFile` already documented the empty path as "no persistence", but on Windows it failed to read `""`.

### Two things the first attempt got wrong (kept honest)

1. **libp2p autorelay cannot build a circuit address on loopback.** Its `cleanupAddressSet` drops private addresses from a relay's advertised set, so a relay on 127.0.0.1 never yields a circuit address. The node now reserves explicitly with `client.Reserve`, and autorelay and `ForceReachabilityPrivate` are not used. The relay service has a reservation address filter, which defaults to public addresses only, and `RelayConfig.AllowPrivateAddrs` opts out of it. The loopback test sets that flag. A real internet relay should leave it false.
2. **libp2p refuses streams on relayed (`Limited`) connections** unless the caller opts in with `network.WithAllowLimitedConn`. It waits about five seconds for a direct upgrade that loopback never produces. `Remote.withStream` now opts in. `IsConnected` and the dial checks treat `Limited` as live. Without that, a relayed peer looked disconnected.

### Tests added (all in-process, 127.0.0.1)

| Test | Covers |
|---|---|
| `TestDeadBootstrapEntryStillJoins` | A02 slice: a dead first bootstrap entry, a live second entry, and the joiner still connects and gets a routing table entry. |
| `TestCampaignProviderRecordIsFoundThroughDHT` | A provider record published by one node is found by another that reached the DHT through a hub. |
| `TestDeviceBehindRelayStillSyncs` | A03 slice: the device is connected only to the relay R. It dials the author through the author's published circuit address and syncs its event. |
| `TestRelayServiceNeedsABudget` | A relay service with no `MaxKbps` is refused. |
| `TestPartitionAndRejoinConverges` | A04 slice: the connection is cut, each side records a different result, and after rejoin both sides hold both results and their ID sets match. |
| `TestArchiveRecoversAfterHostLoss` | A07 slice: the seed and the first archive are closed. Status on the second archive reports the artifact unavailable. A new node then recovers the original bytes from the second archive. |
| `TestArchiveBudgetRefusesArtifactsOverLimit` | The byte budget is enforced and the refusal is reported as `ErrArchiveFull`. |
| `TestRelayAndArchiveEnableWriteTheSettingsStatusReads` (cmd) | The enable commands write `settings.json`, `status` shows the policy, and a relay without a budget is refused. |
| `TestArchiveEnableRequiresAPositiveBudget` (cmd) | A missing or zero `--max-gb` is refused. |
| `TestStatusProbeReportsAvailability` (cmd) | `status` probes a live saved peer. It reports `availability ok` when the peer holds a copy and `availability insufficient` when it does not. |

The new p2p tests also ran with `-count=3`, with no failures.

### Gate output

Commands: `gofmt -l .` printed nothing. `go vet ./...` printed nothing. `go mod tidy` completed. The full suite, run as `go test -count=1 ./...`, gave:

```
ok  	github.com/project-abundance/abundance/cmd/abundance	4.631s
ok  	github.com/project-abundance/abundance/internal/export	5.409s
ok  	github.com/project-abundance/abundance/internal/p2p	22.110s
ok  	github.com/project-abundance/abundance/internal/state	1.262s
ok  	github.com/project-abundance/abundance/internal/store	1.597s
ok  	github.com/project-abundance/abundance/internal/sync	2.256s
?   	github.com/project-abundance/abundance/internal/testkeys	[no test files]
ok  	github.com/project-abundance/abundance/protocol	0.417s
```

The existing tests were not weakened, skipped or deleted. No `t.Skip` was added. The `internal/p2p` package still runs in about 22 s, well under the 2-minute limit.

### Dependency changes (go.mod, go.sum)

- Added as direct: `github.com/libp2p/go-libp2p-kad-dht v0.43.1`. Its transitive deps came in too: `go-libp2p-kbucket`, `go-libp2p-record`, `go-libp2p-routing-helpers`, `go-keyspace`, `refmt`, OpenTelemetry (`go.opentelemetry.io/otel`), `gonum`.
- Upgraded by minimal version selection, not by intent: `pion/dtls/v3` v3.1.4, `pion/stun/v3` v3.1.5, `pion/transport/v4` v4.0.2, `x/net` v0.63.0, `x/tools` v0.53.0, `x/exp`, `x/telemetry`, `blake3` v1.5.1.
- go-libp2p stays at v0.52.0.
- **Toolchain**: `go.mod` already declares `go 1.26.6`, and the installed toolchain is go1.26.6. The brief said Go 1.25. That was not changed.

### Limitations (P1-b)

1. **Not run**: multi-network, NAT, CGNAT, LAN or internet relay tests. Every test is loopback, in one process.
2. **Relay budget is not a rate limit.** `MaxKbps` becomes a per-circuit byte budget (`kbps` × 120 s), enforced by relayv2 as a data limit per circuit. It does not shape live traffic.
3. **Relay re-discovery is not tested.** A03 also asks that a node re-discover its route after the relay goes away. No test covers that path.
4. **Relayed sync is allowed, not preferred.** Sync streams opt in to limited connections immediately. The design's direct-first preference is not implemented. DCUtR runs in the background when it can, but nothing waits for a direct upgrade.
5. **Autorelay and ForceReachability are not used.** Reservations are made explicitly, so AutoNAT does not gate them. AutoNAT is only libp2p's default. On loopback, `AllowPrivateAddrs` is required for reservations to advertise addresses.
6. **DHT is discovery-by-key only.** Provider records exist and can be looked up, but nothing publishes them automatically. `start` does not call `ProvideCampaign`. Peers learned through the DHT are not written into the peer book.
7. **Dead-entry tolerance is shown only with a closed loopback port.** It has not been shown against a real unreachable address or a slow bootstrap.
8. **Archive pulls by sync, not by campaign.** The budget wrapper applies, but the archive does not select artifacts per followed campaign. It pulls whatever the sync pulls.
9. **Pinning is implicit.** The CAS has no eviction, so stored artifacts are never removed. There is no explicit pin set, and the byte count is measured once at start, then tracked.
10. **Replicas are measured on demand.** `status` and `ReplicaStatus` ask peers at that moment. Nothing monitors them continuously. The §5.3 chunk audit and `replication_degraded` public marking are not implemented.
11. **`status` now dials saved peers.** P1-a's `status` dialled nobody. Now it makes an ephemeral node with its own key, dials each saved peer for up to 3 s, and asks for artifact lists. It never answers as the running node. `--no-probe` restores the local-only read.
12. **Partition test is a simulation.** The connection is closed, and the test node runs with no reconnect loop, so the cut is deterministic. The two "concurrent claims" are two different results, not competing claims on one task. The §6.3 conflict policy is still not applied.
13. **No `-race` run**, same as P0-c and P1-a. CGO is off for `modernc.org/sqlite`.
14. **Harness logs left in the tree**: `logs/`, `pi_*.log`, `chain.log`, `gate.log`, and `chain.sh` / `pi_runner.sh` predate this step and were not touched.

---

# STATUS — P2 (consent and policy, approved fixed executors, Python worker, contribute start/stop, deterministic verifier, first synthetic campaign)

Scope implemented: `tasks/T4_P2.md` items 1–7. Built on the P0, P1 layers without rewriting them. No existing Go test was changed or skipped. Everything below was run in this working tree (`D:\toy\Project_Abundance`, not a git repository). Nothing is claimed that was not executed.

## What was added

| Path | What it is |
|---|---|
| `internal/policy/consent.go` | Local consent (`consent.json`, 0600): `contribution_enabled` (off by default), `daily_api_usd` (0 by default), `max_minutes`, allowed executors, allowed adapters, approved campaigns, optional `openai`/`ollama` sections. `Validate` refuses widening values. Integer micro-USD helper. |
| `internal/policy/executors.go` | Allowlist of approved executors pinned by id **and** sha256 of the executor source. Currently one: `exact-match-eval-v1`, sha256 `933c147c…ac43`. |
| `internal/policy/task.go` | `ValidateTask`: the only accepted shape for a remote `task.create` payload. Forbidden keys (command, shell, code, path, input_path, consent, policy, url, …) are refused by name; any other unknown key fails the strict decode; the executor must match id+hash; the adapter must be approved for it; exactly one input, given as a sha256 artifact hash. `EffectiveLimits` clamps runtime and paid cost to local consent, so a task can lower a limit but never raise one. |
| `internal/contribute/worker.go` | Runs `python -B -m abundance_worker run` as a subprocess in a private temp workspace, with a scrubbed environment (only PATH/SYSTEMROOT/TEMP/TMP, UTF-8, no bytecode, and the one API-key variable named by consent). Hard `context` timeout. Checks the result's schema, executor sha256 and dataset sha256. |
| `internal/contribute/ledger.go` | Per-UTC-day spend ledger (`budget-ledger.json`) and the file-based stop request (`contribute.stop`). |
| `internal/contribute/node.go` | `Node`, event emission (sign + local ingest), `PublishCampaign` (campaign.create + task.create, artifacts stored and linked). |
| `internal/contribute/contribute.go` | `Contribute`: loops over approved, available tasks; applies policy; writes `task.claim`, runs the worker, stores the result artifact, writes `result.submitted`, updates the ledger. Failures become signed failed results; paid spend that may have been billed is counted as unknown. |
| `internal/contribute/verify.go` | `Verify`: re-runs the approved executor on the same input with adapter `none` and compares artifact bytes. Writes `verify.report` with verdict `reproduced` (byte-identical) or `disputed`. Refuses non-deterministic adapters. |
| `worker/abundance_worker/` | Python 3.12, stdlib only. `exact_match.py` (the approved executor: normalized exact match, score in parts per million), `budget.py` (reserve before call, settle after, unknown outcome keeps the reservation as spent), `adapters.py` (`none`, `ollama` loopback-only, `openai-compatible` https or loopback, timeouts never retried), `scrub.py` (blocks API-key, bearer, e-mail and phone patterns and literal secret values, in keys and values), `cli.py`, `__main__.py`. |
| `worker/tests/` | 42 pytest tests. `fake_server.py` is a `ThreadingHTTPServer` bound to 127.0.0.1 only. |
| `pytest.ini` | `testpaths = worker/tests`, `pythonpath = worker`. |
| `campaigns/first-benchmark/fixture/qa.jsonl` | 20 Q/A items written by the project author for this step, marked `"source":"synthetic"`, `"license":"CC0-1.0"`. No third-party data. |
| `campaigns/first-benchmark/manifest.json` | Campaign manifest: `synthetic: true`, input sha256 `9d6766fa…c520`, executor sha256 `933c147c…ac43`, adapter `none`, paid cap 0. |
| `campaigns/first-benchmark/baseline/` | `config.json` and the CPU baseline `result.json` (adapter `none`, 0 cost). Result sha256 `c52485037bd6095e5e5473ab4fa2ad6951f1e79d7ab4d4b3a9dd904eb8fab96d`. |
| `cmd/abundance/contribute.go` | `consent set|show`, `contribute start|stop|verify`. Wired into `run()` and the usage text in `main.go`. |
| `internal/policy/policy_test.go`, `internal/contribute/contribute_test.go`, `cmd/abundance/contribute_test.go` | Go tests (see below). |

Event payloads use only integers and strings (the protocol rejects fractional numbers): money is `*_micros`, scores are `score_ppm`. `task.create` names `executor`, `executor_sha256`, `adapter`, `artifact_hashes`, `max_runtime_seconds`, `max_api_cost_micros`. `task.claim` carries `attempt_id` and `expires_at`. `result.submitted` carries `status`, `artifact_manifest`, cost fields and an optional `failure_code`. `verify.report` carries `verdict`, `verifier_policy`, `reason`.

## Acceptance mapping (DEVELOPMENT.md §15, P2 row)

| Requirement | Where it is checked |
|---|---|
| 0 € default, no contribution until opt-in | `TestDefaultIsZeroCostAndNoContribution` in `policy_test.go`; `TestContributionIsOffUntilOptIn` (no events written, `Contribute` and `Verify` refused); `TestContributeStartRefusesWhenConsentIsOff` (CLI). |
| Stop | `TestStopRequestIsWrittenReadAndCleared`; CLI `contribute stop`. Also the session time cap (`max_minutes`) via context deadline. |
| Time / cost caps | `TestEffectiveLimitsAreClampedByConsentNeverRaised`; `TestEffectiveLimitsRefusePaidWithoutDailyBudgetAndWhenDisabled`; `TestPaidRunStopsAtTheDailyBudgetAndNeverPublishesTheKey`. |
| A09 (no re-billing on timeout, budget exhaustion) | Python: `test_openai_timeout_keeps_reservation_as_unknown_and_never_retries`, `test_openai_refuses_before_sending_when_budget_is_too_small`, `test_paid_run_against_a_loopback_fake_writes_no_secret_and_stops_at_budget`. Go: `TestPaidRunStopsAtTheDailyBudget…` (run stops with `BUDGET_EXCEEDED`, ledger equals the result's spend). |
| A08 (secrets not published) | Python: `test_scrub.py` (API key, bearer, e-mail, phone blocked; literal secret value blocked; keys checked). `test_paid_run_…` asserts the secret is absent from the result file. Go: `TestPaidRun…` asserts the key is absent from the stored artifact. |
| A10 (remote cannot steer execution) | `TestValidateTaskRefusesRemoteAttemptsToSteerExecution` (command, shell, code, input_path with `../`, `consent` injection, unknown executor, hash mismatch, unapproved adapter, unknown key, non-hash input, over-cap runtime, fractional cost); `TestRemoteTaskCannotSmuggleACommand` (end to end: refused before any claim is written); `TestTaskKindsCannotCarryPolicyChangesAtProtocolLevel` (`policy.update` is not an event kind). |
| Executor pin | `TestApprovedExecutorHashMatchesTheWorkerSource` fails if `exact_match.py` changes without the allowlist being updated. |
| Deterministic verifier | `TestThreeNodesRunVerifyAndExport`: a second node re-runs and gets `reproduced`. |
| First campaign | `campaigns/first-benchmark`, validated by `test_fixture_is_twenty_synthetic_cc0_items` and the e2e test. |
| End-to-end (3 in-process nodes, cost 0) | `TestThreeNodesRunVerifyAndExport`: author publishes; worker syncs, opts in, runs (`cost_spent_micros` = 0, `cost_unknown_micros` = 0); verifier syncs, re-runs, reports; verdicts sync back; author and worker reach REPRODUCED; export from the verifier passes `export.Check`; a fresh node imports it and reads REPRODUCED. |

## Gate output (final run, this working tree)

```
$ gofmt -l .
(no output)

$ go vet ./...
(no output)

$ go test -count=1 ./...
ok  	github.com/project-abundance/abundance/cmd/abundance	4.112s
ok  	github.com/project-abundance/abundance/internal/contribute	1.280s
ok  	github.com/project-abundance/abundance/internal/export	2.702s
ok  	github.com/project-abundance/abundance/internal/p2p	20.537s
ok  	github.com/project-abundance/abundance/internal/policy	0.357s
ok  	github.com/project-abundance/abundance/internal/state	0.921s
ok  	github.com/project-abundance/abundance/internal/store	0.991s
?   	github.com/project-abundance/abundance/internal/testkeys	[no test files]
ok  	github.com/project-abundance/abundance/protocol	0.357s

$ python -m pytest -q
..........................................                               [100%]
42 passed in 4.19s
```

Go environment: `go1.26.6`, per `go.mod`. Python: 3.12.4, pytest 9.0.2. `go test -race` was not run: cgo is unavailable on this machine, as in P0 and P1.

Counts: `internal/contribute` and `internal/policy` together report 39 PASS lines (top-level and sub-tests) and 0 FAIL. `cmd/abundance` adds 4 new top-level tests in `contribute_test.go`, all passing as part of the package run above. The 42 pytest tests are all new. No `t.Skip` or `pytest.skip` was added. The pre-existing `TestGenerate*` regenerators were not touched.

Harness note: the first version of `internal/policy` had a stray unused identifier and a clumsy executor lookup; both were removed before the final run. Nothing else was changed in existing P0/P1 packages except `cmd/abundance/main.go` (dispatch and usage lines).

## Known limitations and deliberate deviations (P2)

1. **Paid adapters were tested only against loopback fakes.** `openai-compatible` and `ollama` have never been run against a real provider. No real API call was made, and the default cost is 0.
2. **Only the `none` adapter is verifiable.** A re-run of a paid or local-model result could legitimately differ, so `Verify` refuses it (`ErrNotDeterministic`). Those results are not independently checked.
3. **Verifier independence is not enforced.** A node can verify its own result. §7 requires independence, and the report only attributes the verdict to the signing node. The `min_independent_reproductions` threshold is not evaluated by this step.
4. **`contribute start` is a foreground loop, not a daemon.** `contribute stop` writes a file that is read between tasks. A stop request written before `start` is removed when `start` begins. Ctrl+C aborts the current worker run, which is then recorded as a failed result with its cost unknown.
5. **The worker's timeout path (`TIMEOUT` after the runtime limit) is not exercised by a Go test.** The adapter-level timeout (no retry, cost unknown) is tested in Python. The Go path that kills a worker at its limit is code-reviewed only.
6. **Campaign discovery scans every event in the local index**, then filters for `campaign.create`. This is fine for a small index and will not scale.
7. **The CPU baseline is a system check, not a finding.** The `none` adapter answers each question with its last word, so it scores 0 of 20. The fixture is 20 synthetic items. The baseline run's timing is not recorded in the artifact (it would break determinism), and no timing study was done.
8. **The scrubber blocks; it does not redact.** Its phone pattern is a heuristic and may block a result that contains a long run of digits. Prompts are not scrubbed, because the fixture is public.
9. **Cost reservations are worst-case estimates** (one token per prompt character, plus the output cap). They are conservative, so they can stop a run early. The ledger is local only: the provider's own budget limits are not used.
10. **Consent file permissions are not enforced on Windows**, where POSIX mode bits are ignored, the same as the node key.
11. **The end-to-end test syncs in-process** through `sync.NewStorePeer`, not over libp2p. P2 does not claim network behaviour beyond P1.
12. **Ollama cost is treated as 0**, because electricity and device time are not priced. The §13 energy fields are not measured.
13. **`contribute verify` checks contribution consent but not the campaign approval list.** A node that has opted in can verify any result that it holds locally.

---

# STATUS — P3 (local API, §21 metrics contract, zip export, static site, licenses and provenance, check gate, acceptance matrix A01–A12)

Scope implemented: `tasks/T5_P3.md` items 1–6, with the gaps listed below. Built on the P0–P2 layers without rewriting them. No existing test was changed, skipped or deleted. Everything below was run in this working tree (`D:\toy\Project_Abundance`, not a git repository; go1.26.6, Python 3.12.4, pytest 9.0.2). This is a prototype. It is not a release, and nothing here has been tested across networks or by an independent operator.

## What was added

| Path | What it is |
|---|---|
| `internal/api/server.go` | Local HTTP API (DEVELOPMENT.md §10 subset). Loopback-only `CheckLoopbackAddr`/`New`; Host and Origin checks; token required on POST routes. Routes: `GET /v1/status`, `GET /v1/campaigns`, `GET /v1/campaigns/{id}/events` (paged by `after` and `limit`), `GET /v1/artifacts/{hash}`, `GET /v1/metrics`, `POST /v1/contribution/stop`. |
| `internal/api/token.go` | `LoadOrCreateToken`: 32 random bytes, hex, written as `<data-dir>/api-token` with mode 0600 (mode bits are not enforced on Windows). |
| `internal/api/server_test.go` | Tests for the guarantees below. |
| `internal/metrics/metrics.go`, `metrics_test.go` | The §21 dashboard fields, computed from the local index. |
| `internal/export/zip.go`, `zip_test.go` | `ZipDir` (fixed timestamps, deterministic) and `UnzipBundle` (accepts only `manifest.json`, `events.jsonl`, `artifacts/<sha256>`, with a 256 MiB per-member cap). |
| `internal/site/site.go`, `site_test.go` | `Build(bundle-dir-or-zip, out)`: runs `export.Check` first, then writes `index.html` (no script, CSP `default-src 'none'`, all values HTML-escaped), `events.json` and `manifest.json`. A tampered bundle writes nothing. |
| `cmd/abundance/export.go`, `export_test.go` | `abundance export <campaign> --format zip [--out PATH]` and `abundance site build --bundle X --out DIR`. |
| `cmd/abundance/api.go` | `abundance api serve [--listen 127.0.0.1:PORT]`. Refuses any other address and prints the token-file path, never the token. |
| `scripts/check.sh` | Gate: `gofmt -l .` must be empty, then `go vet ./...`, `go test -count=1 ./...`, `python -m pytest -q`. Exits non-zero on the first failure. No network, no paid calls. |
| `LICENSE` | Apache License 2.0 text, copied from the module cache file `cel.dev/expr@v0.23.1/LICENSE` (11358 bytes, standard text, unmodified). |
| `LICENSES/CC-BY-4.0.txt` | CC-BY-4.0 legal code, fetched from `https://creativecommons.org/licenses/by/4.0/legalcode.txt`. |
| `LICENSES/CC0-1.0.txt` | CC0 1.0 Universal legal code, copied from the module cache file `dchest/siphash@v1.2.3/LICENSE`. |
| `NOTICE` | Copyright line (`Project Abundance contributors`, a placeholder holder name chosen by the implementer) and the license map. |
| `campaigns/first-benchmark/fixture/PROVENANCE.json` | Provenance manifest for `qa.jsonl`: author-written, CC0-1.0, no third-party or personal data, sha256 checked against the file. Self-review only. |
| `README.md` | One line under the language selector: `Status: prototype, not released — see docs/STATUS.md`. |

## Changes to existing files

- **SPDX headers:** `// SPDX-License-Identifier: Apache-2.0` on all 47 `.go` files and `# SPDX-License-Identifier: Apache-2.0` on all 14 `.py` files. These are comment-only changes.
- **Executor pin:** the SPDX line changed `worker/abundance_worker/exact_match.py`, so its sha256 moved from `933c147c…ac43` to `0ba21a4648d4062f1e798b9c3cf791ca2a22b193ab205fd6591f3ce301c5e52f`. I updated `internal/policy/executors.go` and `campaigns/first-benchmark/manifest.json`. I regenerated `campaigns/first-benchmark/baseline/result.json` with the worker itself. Only its `executor_sha256` field changed. Its new sha256 is `aba54a792c2361f74d5e608f9a062b5fd3e0599bb2146c096c1a7336482e26a2`. The P2 section above records the old hash as it was at that time and is not edited.
- **`cmd/abundance/main.go`:** dispatch for `export`, `site` and `api`, plus usage lines.

## §21 dashboard contract

| Field | Source in the local index | Null when |
|---|---|---|
| `accepted_unique_results` | tasks with a `succeeded` result and a `reproduced` verify report *(superseded by V07-02: see the note after this table)* | never (count; 0 when none) |
| `attempts_total` | `result.submitted` events | never (count) |
| `failed_attempts` | `result.submitted` with status other than `succeeded` | never (count) |
| `duplicate_attempts` | results beyond the first per task | never (count) |
| `reproducibility_rate` | reproduced / (reproduced + disputed) over `verify.report` | no verify reports |
| `median_reproduction_seconds` | not recorded by any event | **always** |
| `known_api_cost_usd` | sum of `cost_spent_micros` / 1e6 | no results |
| `unknown_cost_attempts` | results with `cost_unknown_micros` > 0 | never (count) |
| `measured_energy_wh` | no energy meter exists | **always** |
| `energy_measurement_coverage` | no energy meter exists | **always** |
| `available_artifacts` | indexed artifacts whose bytes are in the CAS | index has no CAS |
| `replica_availability` | only after a peer probe, which the API does not run | **always** (from the API) |
| `mandatory_founder_cost_usd` | no founder cost accounting exists | **always** |

> **Superseded by V07-02 (v0.7 round 1).** The `accepted_unique_results` definition above no longer applies. It now counts only results whose verification state is `reproduced` under the campaign's minimum-independent-operators policy (default 2, counted per operator label). Signature count, verdict agreement and participant counts are reported separately. Old events are kept and read as `evidence_incomplete`; they are not promoted. See `docs/verification/V07-02.md`. The text below is kept as the P3 record.

`accepted_unique_results` does not check verifier independence, because P2 does not enforce it either. `known_api_cost_usd` includes amounts whose outcome is unknown, so it is a floor, and `unknown_cost_attempts` says how many attempts that affects. The metrics function does a full scan of the local index.

## Guarantees and the tests that check them

| Guarantee | Test |
|---|---|
| Non-loopback, hostname, port-less and port-0 binds are refused | `TestNonLoopbackBindIsRefused`, `TestServeRefusesNonLoopbackWithoutListening` |
| Missing or wrong token on a POST route returns 401 and writes nothing | `TestStateChangingRouteRequiresLocalToken` |
| Foreign Origin returns 403 on reads and writes; same origin with token succeeds | `TestForeignOriginIsRejectedAndSameOriginAccepted` |
| Foreign Host header returns 403 (DNS rebinding) | `TestForeignHostHeaderIsRejected` |
| Method split: GET on a write route and POST on a read route return 405 | `TestWriteRouteRefusesGetAndReadRoutesRefusePost` |
| Unmeasured metric fields are null; observed counts are 0 | `TestMetricsUnmeasuredValuesAreNullNotZero`, `TestEmptyIndexHasNullForUnmeasuredValues` |
| A measured zero cost is 0.0, not null | `TestMeasuredZeroIsZeroAndRatesAreComputed` |
| Bad limit and non-hash artifact requests are refused | `TestEventsRejectsBadLimitAndArtifactRejectsBadHash` |
| Zip members outside the bundle shape are refused | `TestUnzipBundleRefusesAnythingThatIsNotABundleMember` |
| Tampered bundle produces no site; zip with `../` member produces no site | `TestBuildWritesNothingForATamperedBundle`, `TestBuildAcceptsZipAndRefusesZipWithForeignMember` |
| Markup from the bundle is escaped in the HTML | `TestBuildRendersVerifiedBundleWithEscapedValues` |
| CLI refuses an unknown format, path-like campaign ids and an empty campaign | `TestExportRefusesUnsupportedFormatAndUnsafeCampaignIDs`, `TestExportOfAnEmptyCampaignWritesNoZip` |

## Gate output (final run, this working tree)

```
$ bash scripts/check.sh
== gofmt -l .
== go vet ./...
== go test -count=1 ./...
ok  	github.com/project-abundance/abundance/cmd/abundance	4.171s
ok  	github.com/project-abundance/abundance/internal/api	0.207s
ok  	github.com/project-abundance/abundance/internal/contribute	1.359s
ok  	github.com/project-abundance/abundance/internal/export	3.091s
ok  	github.com/project-abundance/abundance/internal/metrics	0.595s
ok  	github.com/project-abundance/abundance/internal/p2p	20.747s
ok  	github.com/project-abundance/abundance/internal/policy	0.350s
ok  	github.com/project-abundance/abundance/internal/site	0.649s
ok  	github.com/project-abundance/abundance/internal/state	0.919s
ok  	github.com/project-abundance/abundance/internal/store	0.989s
ok  	github.com/project-abundance/abundance/internal/sync	1.279s
?   	github.com/project-abundance/abundance/internal/testkeys	[no test files]
ok  	github.com/project-abundance/abundance/protocol	0.360s
== python -m pytest -q
..........................................                               [100%]
42 passed in 4.21s
check.sh: all gates passed
exit 0
```

`gofmt -l .` and `go vet ./...` printed nothing. Python had 42 tests, the same as P2. No `t.Skip` or `pytest.skip` was added. `go test -race` was not run, because cgo is unavailable on this machine, as in P0–P2.

## Acceptance matrix (DEVELOPMENT.md §15, A01–A12)

Status values: PASS means the named test exists and covers the row in the scope stated. PARTIAL names what is missing. NOT RUN means nothing was run for that row. Every test below is in-process or on 127.0.0.1. None of them is a multi-network result.

| ID | Status | Test names | What is missing |
|---|---|---|---|
| A01 | PARTIAL | `TestThreeNodesRunVerifyAndExport` | No test stops the creator process and then creates a new campaign or runs a task. |
| A02 | PARTIAL | `TestThreePeersConvergeAfterPairwiseSync` | No test blocks GitHub, the website and external DBs. Sync is in-process, not over libp2p on separate networks. |
| A03 | PARTIAL | `TestDeviceBehindRelayStillSyncs` | No CGNAT or double-NAT simulation. No test of re-discovery after the relay stops. |
| A04 | PASS (in-process scope) | `TestPartitionConvergesWithoutLoss`, `TestConcurrentClaimsAndDuplicateResultsAreKept` | Only in-process partitions. |
| A05 | PASS | `TestVerifyRejectsTamperedSignature`, `TestVerifyRejectsTamperedPayload`, `TestCheckRejectsATamperedBundle`, `TestSeenDetectsReplay`, `TestOversizedFrameIsRejected`, `TestVerifyRejectsPayloadOver64KiB` | Artifact tampering on the wire is covered by `TestTamperedAndWrongArtifactBytesAreRejected`, which is in the sync package. |
| A06 | PARTIAL | `TestThreeNodesRunVerifyAndExport`, `TestExportImportRoundtripOnAFreshPeer` | No third party re-verifies a bundle it did not get from this code path. The only public content is the synthetic fixture. |
| A07 | PARTIAL | `TestArchiveRecoversAfterHostLoss`, `TestStatusProbeReportsAvailability` | Single host. No real multi-replica network. |
| A08 | PARTIAL | `TestPaidRunStopsAtTheDailyBudgetAndNeverPublishesTheKey`, `test_outbound_scrubber_blocks_a_result_that_would_publish_an_email` | Only heuristic patterns (API key, bearer, e-mail, phone). Prompts are not scrubbed. |
| A09 | PASS (loopback fakes only) | `TestDefaultIsZeroCostAndNoContribution`, `TestPaidRunStopsAtTheDailyBudgetAndNeverPublishesTheKey`, `test_openai_timeout_keeps_reservation_as_unknown_and_never_retries` | No real paid provider has been called. |
| A10 | PASS | `TestRemoteTaskCannotSmuggleACommand`, `TestValidateTaskRefusesRemoteAttemptsToSteerExecution`, `TestTaskKindsCannotCarryPolicyChangesAtProtocolLevel` | No independent security review. |
| A11 | PARTIAL | `TestWriteRouteRefusesGetAndReadRoutesRefusePost` (method split only) | No test downloads a public artifact through the API without a token or an account. |
| A12 | PARTIAL | `scripts/check.sh` (run in this tree only) | No clean machine, no fresh clone, no network created from scratch. |

Also NOT RUN, as required by §15 for P3: at least 3 independent operating peers, and a security review. Neither exists.

## Not completed from T5 and known limitations (P3)

1. **API routes not implemented:** `POST /v1/consent`, `POST /v1/contribution/start`, `POST /v1/peers` and `POST /v1/export` from the §10 table are not registered. They return 404. Use the CLI for those.
2. **Site output:** `site/` links to `events.json` and `manifest.json` but does not copy `artifacts/`. Artifact bytes stay only in the bundle.
3. **CLI success path:** there is no CLI-level test that exports a campaign with events and passes the zip to `site build`. Those steps are covered at package level: `TestExportImportRoundtripOnAFreshPeer`, `TestThreeNodesRunVerifyAndExport` and the `internal/site` tests. An empty campaign was smoke-tested by hand, and it refuses with an error.
4. **Token file permissions on Windows** are not enforced by mode bits. The data directory's ACL is the only protection.
5. **Host check:** only the exact bind address (for example `127.0.0.1:7878`) and `localhost:PORT` are accepted as Host header values. Other host names, including ones that resolve to loopback, are refused.
6. **Campaign list and metrics** scan every event in the local index. This is fine for the prototype index and does not scale.
7. **Copyright holder** in `NOTICE` is a placeholder (`Project Abundance contributors`). The project owner should set the legal name.
8. **Dependencies:** `go.sum` was already present and was not changed. The Go dependency licenses were not audited; `NOTICE` says each keeps its own license.
9. **Security review** (the §21 P3 gate) and independent operators (§15 P3 gate) have not been done.

---

# STATUS — v0.7 round 1 (V07-01 to V07-10)

Base `f52afed` with an uncommitted working tree (`git status` lists the v0.7 changes). Brief: `docs/Project_Abundance_v0.7_NEXT_DEVELOPMENT.md` (Korean). Local plan: `tasks/V07_PLAN.md`. Each task's evidence is in `docs/verification/`. Nothing in this round is committed, tagged, released, or run against real participants.

The status values follow brief §16: PASS, PARTIAL, FAIL, NOT RUN, BLOCKED. A PASS names its scope.

## Per-task status

| Task | Status | Record | Reason and scope |
|---|---|---|---|
| V07-01 CI, supply chain, JCS vectors | PARTIAL | [V07-01](verification/V07-01.md) | Local checks pass; govulncheck findings remediated (Go 1.26.11, gorilla/websocket fix commit), GO-2024-3218 allowlisted — see V07-01 addendum. CI run: pending push. Race job runs only in CI. |
| V07-02 Verification policy and independence | PASS (fixture scope) | [V07-02](verification/V07-02.md) | Two-operator reproduction on real machines: NOT RUN. Tests use in-process fixtures. |
| V07-03 Consent, cost, stop, key file | PARTIAL | [V07-03](verification/V07-03.md) | Real process cancel, mocked API timeout and Windows ACL tested. Unix tests and `-race` not run here. No real paid call. Memory cap validated, not enforced. |
| V07-04 Local network lab, telemetry | PARTIAL | [V07-04](verification/V07-04.md) | Loopback multi-process lab 4/4 PASS (N2, N7, N4-local direct path, N6-local). N1, N3, N5 and cross-operator runs BLOCKED (need three independent operators). Telemetry not reachable from the CLI. |
| V07-05 Adapter contract, manual CLI | PARTIAL | [V07-05](verification/V07-05.md) | CLI PASS. Real model smoke NOT RUN (no model or provider approved). |
| V07-06 Eval harness S1 to S4 | PASS (fixture only) | [V07-06](verification/V07-06.md) | Real model outputs NOT RUN; held-out run NOT RUN. Report labelled `fixture-only`. No claim about collective intelligence. |
| V07-07 Site artifact copies | PASS (local) | [V07-07](verification/V07-07.md) | Symlink refusal test skipped on this Windows host (no symlink privilege). |
| V07-08 Operator onboarding | PARTIAL (document only) | [V07-08](verification/V07-08.md) | Real participants BLOCKED (independent operators and reviewed release do not exist). |
| V07-09 Security and supply-chain gate | Documents PASS; independent review BLOCKED | [V07-09](verification/V07-09.md) | SECURITY.md, THREAT_MODEL.md and CHANGELOG.md written. Independent review BLOCKED. SBOM script not implemented. |
| V07-10 Release design | NOT RUN (design only) | [V07-10](verification/V07-10.md) | `docs/RELEASE.md` only. No release workflow, tag, signature, SBOM or release. |

## A01–A12 (brief §14)

Rule used this round: a row is PASS only when every §14 requirement for it has evidence. Where the baseline was PASS but a §14 requirement was not evidenced, the row is marked PARTIAL and the change is labelled "downgraded". Rows move up only on the evidence named.

| ID | Baseline (f52afed) | Round 1 | Evidence and scope | Still open |
|---|---|---|---|---|
| A01 | PARTIAL | PARTIAL | V07-04 N2 founder-off on loopback, separate processes | Independent real nodes after founder shutdown: BLOCKED |
| A02 | PARTIAL | PARTIAL | No change | Multi-network operation without GitHub, web or central DB: BLOCKED (N3) |
| A03 | PARTIAL | PARTIAL | V07-04 N4-local, direct path only (relay killed, direct link kept) | NAT/CGNAT tests (N5) BLOCKED; relayed path not driven in the lab; re-discovery untested |
| A04 | PASS (in-process) | PASS (in-process and loopback multi-process) | V07-04 N7 partition and rejoin: six ids, no loss or duplicate | Not across networks |
| A05 | PASS | PARTIAL (downgraded) | Existing signature, replay and size tests; V07-07 artifact checks | Compression-bomb and path tests for archive import not added (V07-03 item 1) |
| A06 | PARTIAL | PARTIAL | V07-02 verification states; V07-06 offline rescoring of a bundle | Third-party re-verification of a public bundle: NOT RUN |
| A07 | PARTIAL | PARTIAL | V07-04 N6-local archive restore on loopback; payload hashes match | Independent archive replicas: BLOCKED |
| A08 | PARTIAL | PARTIAL | V07-03 scrubbing of stderr and errors; V07-05 import refusal; V07-06 canary scan | Prompts not scrubbed; pattern-based; full publication-path coverage not shown |
| A09 | PASS (loopback fakes) | PARTIAL (downgraded) | V07-03 reservation, timeout, cancel and ledger tests; no paid call | Real approved model smoke: NOT RUN |
| A10 | PASS | PARTIAL (downgraded) | V07-03 remote task rejection tests | Independent security review: BLOCKED |
| A11 | PARTIAL | PASS (loopback fixture scope) | V07-07 site copies artifacts; loopback read without credentials matches every sha256 | Download from a non-loopback host: NOT RUN |
| A12 | PARTIAL | PARTIAL | V07-01 CI definition; local gate | Clean clone and clean machine install: NOT RUN; V07-08 participants BLOCKED |

## G0–G4 (brief §14)

| Gate | Status | Reason |
|---|---|---|
| G0 Local | PASS (see CI addendum below) | Local gates passed in V07-01 to V07-07 records (gofmt, vet, Go tests, pytest). Not met in full: CI result pending push; `-race` not run locally; no clean clone. |
| G1 Distributed | BLOCKED | Needs three or more independent operators on separate networks and N1 to N7 results. Not available. |
| G2 Research | BLOCKED | Needs an approved model's non-risky output submitted and two or more independent verifications. Harness ready; only fixture output exists. |
| G3 Public evidence | BLOCKED | Needs a third party to download the public bundle and score it offline. Local rescoring and mirror checks pass in fixture scope only. |
| G4 Release | BLOCKED | Requires G1 to G3, independent security review and a signed candidate. None exists. |

CI result: **pending push**. No CI run URL exists for this round.

## Open issues

1. **Intermittent panic in `internal/p2p`** (`basic_host.newStreamHandler`, go-libp2p v0.52.0). Seen once in a full run in V07-04 and once in V07-06. Not root-caused; full panic text was not captured. Repeat with `go test -count=20 ./internal/p2p/` and keep the full output.
2. **One transient `disputed` verdict** in `internal/contribute` (`TestThreeNodesRunVerifyAndExport` or `TestVerifierWithoutOperatorLabelIsUnconfirmed`) during a full run while other workstreams edited the package. Not reproduced in later runs. Not root-caused.
3. **govulncheck allowlist.** `scripts/govulncheck_allowlist.json` allowlists **GO-2024-3218** (go-libp2p-kad-dht; no upstream fix; reviewed 2026-12-06). This is a review decision, not a fix. The V07-01 run also reported standard-library findings (fixed in go1.26.9 to go1.26.11; `go.mod` pins go1.26.6) and GO-2026-6278 in gorilla/websocket. Those were not re-run or confirmed closed in this round.
4. **`-race` runs only in CI.** No C compiler on the development machine. The first CI run is the evidence.
5. **Unix-only checks not executed here:** key-file permission tests, process-group kill tests, symlink refusal test (skipped on Windows).
6. **Memory cap not enforced** (validated only). Windows tree-kill uses `taskkill /T`, not a job object.
7. **Real providers never called.** Cost behaviour under real billing is unmeasured.

## Superseded P3 semantics

The P3 description of `accepted_unique_results` (the §21 table and the note below it) is superseded by V07-02. Those lines are kept as the P3 record and carry a "superseded" note. The current definition is in `docs/verification/V07-02.md`.

## Documents added or updated this round

- Policy and public documents: [SECURITY.md](../SECURITY.md), [docs/THREAT_MODEL.md](THREAT_MODEL.md), [CHANGELOG.md](../CHANGELOG.md), [docs/OPERATOR_ONBOARDING.md](OPERATOR_ONBOARDING.md) (draft, NOT LIVE), [docs/RELEASE.md](RELEASE.md) (design only).
- Linked from [README.md](../README.md), [JOIN.md](../JOIN.md) and [docs/ko/README.md](ko/README.md).

Link check over all Markdown files in the repository, run after these edits: 37 files, 102 relative links, 0 broken, 0 advisory anchor misses.

### v0.7 round 1 — CI result (supervisor addendum, 2026-12-06)

First CI runs on GitHub-hosted runners exposed three defects, all fixed:

1. **`internal/p2p` intermittent panic — root-caused and fixed.** `Node.Close` registered a `nil` stream handler (`SetStreamHandler(ProtocolID, nil)`); a stream arriving during shutdown called it and panicked inside go-libp2p's `SetStreamHandler` wrapper (reproduced on `windows-latest`). Now `RemoveStreamHandler(ProtocolID)`. Commit 758d659.
2. **Implicit system proxy in the Python worker (security).** `urllib` honoured environment/Windows-registry proxy settings, so a paid adapter could send the API key through a proxy the participant never configured. The worker now uses an opener with no proxies; regression test `test_system_proxy_settings_are_never_used_implicitly` (fails without the fix). Commit 714a4bd. The worker's scrubbed error is now kept locally (`Node.LastWorkerError`, never published) instead of being dropped.
3. **zizmor invocation** (`python -m zizmor` → `zizmor`). Commit 758d659.

CI run on 714a4bd: **all jobs success** — test (ubuntu/macOS/windows), go race detector (ubuntu, `CGO_ENABLED=1`), supply-chain and workflow audit (govulncheck gate with GO-2024-3218 allowlisted, pip-audit, zizmor): https://github.com/Lay4U/Project_Abundance/actions/runs/47571274908

G0 Local is therefore **PASS** for the tested scope (clean CI checkout, 3 OS, race on Linux). Unix-only key-file/process-group tests ran on the ubuntu/macOS jobs. Dependabot opened update PRs; they are not auto-merged and need owner review.


## v0.7 round 2 — simulations and remaining work (2026-12-06)

External resources (independent operators, approved paid model, independent human review) are unavailable, so they were replaced by **simulations, labelled SIMULATED everywhere**. A simulation never upgrades a real-world acceptance row to PASS.

| Item | Result | Evidence |
|---|---|---|
| R2-A import hardening (zip bomb, traversal, duplicates, symlinks; mirror MIME/licence) | done | docs/verification/R2-A.md |
| R2-B per-peer rate limits, gossip budget, AutoNAT v2 telemetry, `start --telemetry` | done | R2-B.md |
| R2-C worker memory cap (Windows job object, Linux prlimit), result-hash split, operator id | done (macOS: no cap) | R2-C.md |
| R2-D `campaign publish`, imported-result scoring, `eval generate` S1–S4 | done | R2-D.md |
| R2-E multi-network NAT lab | **SIMULATED PASS N1–N7**; DCUtR works through port-preserving NAT, fails through symmetric NAT, as expected | R2-E.md addendum |
| R2-F real tiny model (Ollama 0.40.21, qwen2.5:0.5b, Apache-2.0) S1–S4 on dev | **SIMULATED** smoke passes in CI; not capability evidence | R2-F.md |
| R2-G reproducible release dry-run, SBOM, ephemeral minisign; SAST (gosec, bandit, semgrep) | done; gosec HIGH 0 (one documented G404 exclusion) | R2-G.md |
| R2-H independent security review | AI reviewer outside the authoring agents: 5 HIGH, 1 MED, 3 LOW, all HIGH/MED fixed with regression tests; **human independent review still BLOCKED** | R2-H-review.md |
| Flaky tests | 3 root-caused and fixed (artifact wait, ledger lock queue, worker start margin) | R2-FLAKES.md |

Security-relevant behaviour changes in this round: campaign approvals bind to the creator key; verification counts only locally trusted verifier keys (default: none, so nothing is `reproduced` until a node trusts verifiers); held-out v1 of collective-eval-v1 is marked compromised and replaced by a salted-commitment v2; the worker refuses HTTP redirects.

Still BLOCKED (needs people or money): runs across real independent networks and operators, a real approved model evaluation on held-out data, an independent human security review, a signed release.

### Round 2 CI evidence (2026-12-06)

| Workflow | Commit | Result |
|---|---|---|
| ci (3 OS tests, race, supply-chain + zizmor) | c231e28 | success — https://github.com/Lay4U/Project_Abundance/actions/runs/47602124742 |
| netlab (SIMULATED N1–N7, artifact `netlab-results`) | 3299d47 | success, all scenarios PASS — https://github.com/Lay4U/Project_Abundance/actions/runs/47601905912 |
| sast (gosec, bandit, semgrep) | 2484ac8 | success — https://github.com/Lay4U/Project_Abundance/actions/runs/47596776976 |
| model-smoke (SIMULATED, qwen2.5:0.5b) | 2484ac8 | success — https://github.com/Lay4U/Project_Abundance/actions/runs/47597069984 |
| release-dryrun (reproducible build, SBOM, ephemeral signature) | 2484ac8 | success — https://github.com/Lay4U/Project_Abundance/actions/runs/47597073298 |

Dependencies: go-multihash 0.3.0 (PR #2 merged); modernc.org/sqlite 1.64.0 (c231e28, supersedes PR #1). govulncheck: only GO-2024-3218 reachable (allowlisted, no upstream fix).
