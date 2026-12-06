# R2 flake investigation: p2p artifact check and ledger lock

## Task

Root-cause and fix two intermittent test failures:

1. `internal/p2p` `TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss` failed with "artifacts do not hash to their addresses" under load.
2. `internal/contribute` `TestLedgerCapHoldsAcrossConcurrentReservations` failed under full-package load with "ledger is locked by another process".

Scope: `internal/p2p/`, `internal/contribute/ledger*.go` and their tests. `internal/store/cas.go` was read and is not changed.

## Status

- Flake 1: fixed. Root cause is a test synchronization gap. Repro 2 of about 70 failing before, 0 of 60 after, both under parallel load.
- Flake 2: fixed. Root cause is a lock wait budget measured from each waiter's start, while holders are serialized behind a slow Windows disk. Repro 1 of 50 failing before (plus 0 of 50 in a separate hold-timing run, so 1 of 100 overall, approximate), 0 of 50 after, all under parallel load. Regression test fails before the fix and passes after.
- Gates: `gofmt -l .` empty, `go vet ./...` exit 0. `go test -count=1 ./...` exit 1 in one package: `internal/contribute` cancel tests `TestRuntimeLimitKillsTheWorkerProcessTree` and `TestPaidTimeoutSettlesTheReservationAsUnknown` fail only under parallel load. Out of scope; see Limitations.

Base: `e380947`, uncommitted working tree. Nothing committed.

## Root causes

### Flake 1: artifact check reads addresses whose bytes have not arrived yet

- `internal/store/index.go:313` (`registerArtifactRefs`): when gossip ingests an event, the artifact address it references is registered in the `artifacts` table at once, with size 0 and no bytes. The comment states this is intentional, so an incomplete copy is visible to `VerifyArtifacts`.
- Bytes arrive only through a sync pull (`internal/p2p/node.go` `syncWithKnownPeers` / `pullFrom`). Gossip does not fetch artifacts (`grep` finds no artifact fetch in `gossip.go`).
- `internal/p2p/p2p_test.go` (end of `TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss`) waited only for the events to arrive, then called `verifyArtifacts()` immediately. On node C, the artifact pull could still be in flight, so `VerifyArtifacts` reported the registered-but-unfetched address.
- Confirmed by instrumentation (temporary, removed): the failing hash was on C only. `cas.Verify` returned `store: artifact not found`, `os.Stat` returned "The system cannot find the file specified". In a second failure, the same hash had 22 bytes on disk when re-checked a moment later, so the bytes had arrived after the check.
- Store write path (`internal/store/cas.go` `Put`): temp file, `Sync`, `Close`, `Rename`, then re-read and re-hash. Not the cause. No file deletion anywhere in `internal/store` or `internal/p2p` (grep).

### Flake 2: lock wait budget is exhausted by queueing, not by a stuck lock

- `internal/contribute/ledger.go` `acquireLedgerLock`: `ledgerLockWait = 10s` was measured from each waiter's own start. `withLedger` serializes all writers on one lock file, so with 25 contenders a waiter queues behind up to 24 holders.
- Measured under load (temporary instrumentation, removed): a single lock hold reached about 0.85s, and the save (`WriteFile` + `Rename`) reached about 0.83s. Failing waiters had waited 6 to 10.3s with attempt counts up to 27. The lock file was present with `The file exists`, as expected for a live holder.
- Refuted: a silent failed `os.Remove` leaving a stuck lock. The instrumented unlock logged no `unlock remove failed` in any run. Also no stale-takeover race (lock files are milliseconds old).

## Evidence

Flake 1, `go test -run TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss`:

| Run | Load | Result |
|---|---|---|
| `-count=50` alone, unmodified | none | 50/50 pass |
| `-count=60 -v`, instrumented (temporary `[DEBUG-7c2e]`), parallel `-count=3 -p 8 ./internal/...` load | parallel | 2 failures (`[DEBUG-7c2e]` lines on node C; `artifact not found`, then bytes present on re-check). The log file was written by overlapping invocations, so the denominator is approximate (about 70 started) |
| `-count=60 -v`, fix applied | parallel `-count=3 -p 8 ./internal/...` | 60/60 pass; the load run's p2p package was `ok` |

Flake 2, `go test -run TestLedgerCapHoldsAcrossConcurrentReservations ./internal/contribute/`:

| Run | Code | Load | Result |
|---|---|---|---|
| `-count=50` (instrumented acquire timing) | unfixed | parallel | 1 failure: 8 granted, `want exactly 10`; `ledger is locked by another process ... The file exists`; failing waiters had waited 6.2s, 8.6s, 10.3s with attempt counts 10 to 17 |
| `-count=50` (hold/save timing) | unfixed | parallel | 0 failures; max hold 0.85s, max save 0.83s, max single acquisition 1.0s |
| `-count=50` | fixed | parallel | 0 failures |
| `TestLedgerLockWaitFollowsAMovingQueue` | unfixed | none | FAIL at 11.10s: `waiter timed out behind a queue that kept moving` |
| `TestLedgerLockWaitFollowsAMovingQueue` | fixed | none | PASS at 11.13s |
| `TestStaleLedgerLockIsTakenOver`, `TestLedgerCapHoldsAcrossConcurrentReservations` | fixed | none | PASS |

Environment: Windows 11, Go 1.26.11. Load is `go test -count=N -p 8 ./internal/...` run concurrently with the repro (other agents' packages were also building and running).

## Changed files

- `internal/contribute/ledger.go`: `acquireLedgerLock` restarts the wait budget whenever it observes a new lock file (new modification time), so it bounds a stuck holder rather than a moving queue. Stale takeover at `ledgerLockStale` and the `ledgerLockWait` constant are unchanged. About 10 lines.
- `internal/contribute/ledger_test.go`: new `TestLedgerLockWaitFollowsAMovingQueue` (about 11s): the lock changes hands every 200 ms for longer than `ledgerLockWait`, then is released; the waiter must acquire.
- `internal/p2p/p2p_test.go`: the artifact check in `TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss` now waits (`waitFor`, bounded by `waitTimeout`) until the artifacts the events reference have their bytes, instead of checking once. Test-only; no product code changed.
- `docs/verification/R2-FLAKES.md`: this file.

No product code in `internal/p2p` or `internal/store` changed.

## Commands

```
gofmt -l .
go vet ./...
go test -count=1 -v -run TestLedgerLockWaitFollowsAMovingQueue ./internal/contribute/
go test -count=50 -v -run TestLedgerCapHoldsAcrossConcurrentReservations ./internal/contribute/
go test -count=60 -v -run TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss ./internal/p2p/
go test -count=2 -p 8 ./internal/...        # load generator, run concurrently
go test -count=1 ./...                      # full gate
```

## Limitations

- The full-suite gate is not green: `internal/contribute` `TestRuntimeLimitKillsTheWorkerProcessTree` and `TestPaidTimeoutSettlesTheReservationAsUnknown` fail with `pids: open ...\abundance_worker\pids.txt: The system cannot find the file specified` (`cancel_test.go:137`, `:266`). They pass alone (5/5, `-count=5`). They fail only under parallel load. Both failures appeared in load runs whose ledger code was at base (the `r2_load_after` run) and in the full gate. Root cause not investigated: the fake worker (a Python child, `cancel_test.go:21-34`) writes `pids.txt` at startup, and the test reads it after a 2s timeout, so under load the file can be missing. This is a test-timing assumption in `cancel_test.go`, outside this task's file scope. Not fixed; a follow-up should either wait for the file with a bounded poll or write it before the worker starts.
- Flake 1 is closed by a test synchronization fix, not a product change. If artifact pulls are ever expected to complete before an event is observable, that is a product question and is not answered here.
- Flake 2: the fix changes the failure mode, it does not shorten holds. Holds of about 1s under heavy Windows I/O still exist. Two contenders that both starve for more than `ledgerLockWait` without any handoff would still fail; that is a genuinely stuck holder and is still reported.
- Repro counts are small (50 to 60 per configuration). A clean 50/50 does not prove the absence of a rarer failure. The "before" counts come from instrumented runs whose log files were partly interleaved, so they are approximate.
- The regression test takes about 11s. It is not skipped in `-short`.

## Rollback

To undo this investigation (only these three files were changed by this task):

```
git checkout -- internal/contribute/ledger.go internal/contribute/ledger_test.go internal/p2p/p2p_test.go
rm docs/verification/R2-FLAKES.md
```

Run only if no other agent has uncommitted edits in those three files.
