# TASK P0-b (implementer: pi / strata185)

Prereq done: protocol/ (canonical, event Sign/Verify/Seen), internal/store/cas.go. Read docs/STATUS.md, DEVELOPMENT.md §6.1-6.3, §10 "SQLite schema draft", §15 A04/A05/A06.

## Scope
1. `internal/store/index.go` — SQLite event index using `modernc.org/sqlite` (pure Go, pin exact version in go.mod). Tables `events`, `event_parents`, `artifacts` per §10. `Ingest(e)` = Verify + insert idempotently (duplicate id = no-op, not error). `Rebuild(events)` recreates index from scratch. WAL mode.
2. `internal/sync/sync.go` — transport-agnostic peer sync: interface `Peer { Have() []string; Get(ids) []Event }`; `SyncFrom(local, remote)` pulls missing ids, verifies each, ingests; rejects tampered events without stopping the rest. Parents missing locally are fetched first.
3. `internal/export/export.go` — export a campaign to a directory bundle: `events.jsonl` (sorted by id) + `artifacts/<hash>` + `manifest.json` (sha256 of each file). `Import(dir)` verifies every hash and signature, rejects any tamper.
4. Tests (`go test ./...`):
   - 3 in-process peers A,B,C each with own temp SQLite + CAS. A creates campaign+task, B claims+submits result, C verifies. After pairwise sync all three hold identical event id sets. Then stop A (drop it) — B and C still sync and add a new event (A01 slice).
   - Partition: B and C each add events while disconnected, then sync → both converge with no loss (A04).
   - Tampered event / tampered artifact / replay rejected (A05).
   - Export → Import on a fresh peer reproduces identical event set; tampered bundle rejected (A06).
5. Update docs/STATUS.md (append P0-b section with real `go test -count=1 ./...` output and limitations).

## Rules
- No real network, no libp2p yet, no central server, no global lock. Only dependency allowed: modernc.org/sqlite.
- gofmt -w ., go vet ./..., go test -count=1 ./... must pass. Do not weaken existing tests.
