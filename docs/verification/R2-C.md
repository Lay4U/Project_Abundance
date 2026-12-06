# R2-C — Worker memory cap, run-metadata split, operator independence

## Task

R2-C (see `tasks/V07_ROUND2.md`, row R2-C): enforce the worker memory cap (Windows job object, Unix RLIMIT_AS), end process-tree kill on Windows through the job object, move run-environment facts out of the hashed result into unsigned local run metadata with schema versioning, record the executor `operator_id` on `result.submitted`, and make verification treat an operator-equal verifier and declared conflicts as not independent.

## Commit

Base `2f178d1`. Uncommitted working-tree changes. Nothing was committed. Other agents' files in the same tree (`internal/export`, `internal/site`, `internal/p2p`, `cmd/abundance/main.go`, `docs/verification/R2-A.md`) are not part of this record.

## Status

PARTIAL. Windows: memory cap, job-object cancel and the result split are verified by executed tests on this machine. Linux: the RLIMIT_AS code compiles (`GOOS=linux go vet`) but its test was NOT executed here. macOS: documented, no enforcement. `-race` was NOT run (no gcc).

## Scope

1. **Memory cap.**
   - Windows: each run gets a job object created before the worker starts, with `JOB_OBJECT_LIMIT_JOB_MEMORY` (tree-wide committed memory, `max_memory_mb`) and `KILL_ON_JOB_CLOSE`. The started worker is assigned to it. If assignment fails, the run fails closed and the worker is killed.
   - Cancel and timeout kill terminate the job (`TerminateJobObject`). `taskkill /T /F` is only the fallback when termination fails.
   - Linux: `RLIMIT_AS` is set on the running child with `prlimit(2)` (`golang.org/x/sys/unix`, already a direct requirement).
   - macOS and other Unix: no enforcement. macOS does not enforce `RLIMIT_AS`. The process-group kill is unchanged.
   - `ErrWorkerMemoryLimit` maps to failure code `MEMORY_LIMIT`. Detection is best effort: on Windows, the job's peak committed memory reached the cap, or the worker printed a Python `MemoryError`; on Linux and macOS, only a `MemoryError` on stderr after a failure.
2. **Hashed result vs run metadata.**
   - Worker result schema is now `abundance-worker-result/2`. Hashed bytes hold identity and results only: schema, executor, executor_sha256, adapter, dataset_sha256, metric, status, failure_code, total, completed, correct, score_ppm, model_id, provider, limits.max_output_tokens.
   - Run facts go to a second file, `--meta`, with schema `abundance-worker-run-metadata/1`: timeout_s, provider_version, observed_cost_micros, failure_cause, cost, limits.budget_micros. The CLI writes it only when `--meta` is given. Go always passes it; a missing or malformed file is a run failure.
   - Go adds `runtime_s` (observed wall time) and writes the whole record to `<DataDir>/run-metadata/<attempt>.json` (mode 0600, unsigned, never published). It is not in the event payload or the artifact.
   - Backward compatibility: schema 1 results (timeout_s and cost inside the hashed bytes) still verify. The verifier compares them on the reproducible fields only (required: executor, executor_sha256, adapter, dataset_sha256, status, total, completed, correct, score_ppm; optional when present: metric, failure_code, model_id, provider). Schema 2 must match byte for byte.
   - The verifier's timeout echo (`declaredTimeout`) is removed.
3. **Operator independence.**
   - `result.submitted` records `operator_id` (self-declared label of the executor).
   - In `internal/state`, a verifier whose `operator_id` equals a non-empty executor `operator_id` is `same_operator` (not counted, no unconfirmed flag).
   - `conflict_of_interest` must be in a closed set: `none`, `shared_operator`, `shared_host`, `employment`, `financial`, `other`. A value outside the set is `invalid_conflict_declaration` and makes the result `independence_unconfirmed`. Any declared kind other than `none` excludes the verifier.
4. **Tests.** See below.

## Changed files

| File | Change |
|---|---|
| `worker/abundance_worker/adapters.py` | `identity_contract()` (hashed), `run_metadata()` (unsigned), `FAILURE_CAUSES` kept; `result_contract` and `OUTPUT_SCHEMA_VERSION` removed |
| `worker/abundance_worker/cli.py` | Schema 2 hashed doc; optional `--meta`; outbound block also updates the failure code in the metadata |
| `worker/tests/test_result_contract.py` | Rewritten: hashed keys present, run facts absent from hashed doc, facts checked in meta; two runs with different timeouts hash identically |
| `worker/tests/test_cli.py` | Asserts the hashed doc has no run facts |
| `internal/contribute/worker.go` | Guard-based runWorker, `RunMetadata`, `readRunMetadata`, `ErrWorkerMemoryLimit`, `pythonMemoryError` |
| `internal/contribute/proc_windows.go` | Job object guard: create with limits, assign, terminate, peak memory, close (kill-on-close) |
| `internal/contribute/proc_unix.go` | Guard for Unix (process-group kill, memory check) |
| `internal/contribute/proc_linux.go` (new) | `applyMemoryLimit` with `prlimit` RLIMIT_AS |
| `internal/contribute/proc_other.go` (new) | No-op `applyMemoryLimit` on macOS and other Unix, documented |
| `internal/contribute/contribute.go` | `maxMemoryBytes` from consent, `MEMORY_LIMIT` code, `operator_id` on result, local run record |
| `internal/contribute/verify.go` | Schema-aware `compareReproduction`, `sameReproducibleFields`; timeout echo removed |
| `internal/state/state.go` | `Result.OperatorID` parsed from `result.submitted` |
| `internal/state/verification.go` | `conflictKinds` closed set, `ExclusionInvalidConflict`, executor-operator exclusion |
| `internal/state/verification_test.go` | Conflict case uses a valid kind; new cases: invalid conflict value, executor-operator verifier excluded; fixture result carries `operator_id` |
| `internal/contribute/memory_limit_test.go` (new, build tag `windows \|\| linux`) | Memory hog stopped at a 256 MiB cap with `ErrWorkerMemoryLimit`; same hog uncapped is not reported as memory limit |
| `internal/contribute/verify_format_test.go` (new) | Schema 2 reproduces byte for byte; schema 1 with its own timeout reproduces; schema 1 with a wrong score is disputed; tampered schema 2 is disputed; hashed result has no run facts |

## Commands executed

```
gofmt -l .                                          -> (empty)
go vet ./...                                        -> exit 0
GOOS=linux go vet ./internal/contribute/ ./internal/state/   -> ok
GOOS=darwin go vet ./internal/contribute/           -> ok
go test -count=1 ./...                              -> all 15 packages ok (final run)
go test -count=1 -v -run 'MemoryHog|WithoutACap|Schema|Tamper|RunEnvironment' ./internal/contribute/  -> all PASS
go test -count=3 -run TestLedgerCapHoldsAcrossConcurrentReservations ./internal/contribute/ -> ok (passes alone)
python -m pytest -q  (worker/)                      -> 52 passed
```

## Tests passed / failed / skipped

- Go, whole repo, final run: all packages ok, 0 FAIL.
- Python: 52 passed, 0 failed.
- New Go tests on Windows, all PASS: memory hog killed at cap with `MEMORY_LIMIT`; uncapped hog not reported as memory limit; schema 2 byte-for-byte reproduction; schema 1 reproduction with its own timeout; schema 1 wrong score disputed; tampered schema 2 disputed; hashed result has no run facts; state cases for operator-equal verifier and invalid/declared conflict values.
- Existing cancel tests (`TestCancelKillsTheWorkerProcessTree`, `TestRuntimeLimitKillsTheWorkerProcessTree`) now run through the Windows job object; the grandchild is killed by the job. They PASS.
- One earlier failure: `TestLedgerCapHoldsAcrossConcurrentReservations` failed once under full-package load with "ledger is locked by another process" (the ledger lock file was not yet free). It is in code this task did not change. It passed alone three times and in the final full run. It is load-sensitive and should be watched.
- Skipped: none added.

## Evidence

- Memory: `TestMemoryHogIsStoppedAtTheCapAndReportedAsMemoryLimit` (256 MiB cap, 1 GiB request) returns `ErrWorkerMemoryLimit`. Its uncapped twin exits 0 with no result and returns `ErrWorkerFailed`, so the cap is what causes the classification.
- Hashed bytes: `TestRunEnvironmentFactsAreNotInTheHashedResult` checks that no `timeout_s`, `cost`, `observed_cost_micros`, `provider_version` or `output_schema_version` key exists in the artifact. `test_two_none_runs_hash_identically_even_with_different_timeouts` checks identical bytes for timeouts 5 and 500.
- Verify: schema 1 artifact with `timeout_s` 25 (verifier default 30) reproduces. Old echo not needed.
- Operator: `same_operator` exclusion case in `verification_test.go`.

## Security, licensing, cost

- No model or provider call. No paid path was run.
- The job object and RLIMIT_AS are local resource limits, not a sandbox. They do not restrict file or network access of the worker.
- Run metadata is local, unsigned, mode 0600, and holds no key, host name, or prompt. It is never published.
- The hashed result still goes through the outbound and secret checks before it is written.
- `operator_id` remains a self-declared label, not proof of independence.

## Limitations

- **Linux not executed.** `memory_limit_test.go` builds for Linux (`GOOS=linux go vet`) but was not run. RLIMIT_AS on Python startup and the MemoryError path are unverified there.
- **macOS: no enforcement.** `RLIMIT_AS` is not enforced by macOS; memory cap is validated only. A Unix-only `MemoryError` check still runs if the worker fails.
- **Attach window.** The worker starts before it is assigned to the job object (Windows) or before `prlimit` is applied (Linux). A child spawned in that first milliseconds is not capped (Windows) or the early allocation is not capped (Linux). Fixing this needs a suspended-start path, not done here.
- **Best-effort classification.** On Linux and macOS, `MEMORY_LIMIT` depends on Python printing `MemoryError`. A worker that dies from the OS OOM killer reports `WORKER_ERROR` instead.
- **`-race` not run** (no gcc on this machine).
- **Verifier policy string unchanged** (`deterministic-rerun-v1`). The comparison rule changed for schema 1; the reason text in `verify.report` says which rule ran.
- **Legacy results with no `model_id`/`provider`** (pre-V07-05) are compared on the required fields only, so they still verify.
- **Local run record is not searchable** by the CLI yet.

## Remaining

1. Run the Linux memory test and the full test set on a Linux host (or CI) and record it here.
2. Run `go test -race` on a host with CGO.
3. Close the attach window (suspended start on Windows; a pre-exec helper or `prlimit` retry on Linux).
4. Decide whether to bump the verifier policy version when the schema 1 comparison rule is retired.
5. Watch the ledger lock contention under full-package load.

## Rollback

- Revert `worker/abundance_worker/adapters.py`, `cli.py` and the two Python test files to base. Old `result_contract` and `OUTPUT_SCHEMA_VERSION` come back.
- Revert `internal/contribute/worker.go`, `contribute.go`, `verify.go`, `proc_unix.go`, `proc_windows.go`; delete `proc_linux.go`, `proc_other.go`, `memory_limit_test.go`, `verify_format_test.go`.
- Revert `internal/state/state.go`, `verification.go`, `verification_test.go`.
- Results written as schema 2 (`abundance-worker-result/2`) will not be accepted by the base Go code, which expects schema 1; re-run or discard them. Local run records are under `<DataDir>/run-metadata/` and can be deleted.
