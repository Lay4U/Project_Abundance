# R2-B — p2p sync budgets, AutoNAT v2 telemetry, `start` telemetry and lab relay flags

## Task

R2-B from `tasks/V07_ROUND2.md`: per-peer rate limits and budgets on the sync stream server; GossipSub announcement cap per peer; AutoNAT v2 per-address telemetry; `abundance start --telemetry FILE`; `abundance start --allow-private-relay-addrs` (lab only). Owned files: `internal/p2p/` and the `start` subcommand in `cmd/abundance`.

## Commit

Base `2f178d1`, uncommitted working-tree changes. Nothing was committed.

## Status

**Implemented and tested locally, with one open flake and two stated limitations.** All gates pass on the final tree. Not verified on a real network. The per-peer limits are keyed on libp2p peer ID, so they do not bound a peer that rotates IDs.

## Scope

1. **Sync server budgets** (`internal/p2p/limits.go`, `serve.go`).
   - Per remote peer, a token bucket for requests per second and a token bucket for bytes per second. Bytes count inbound request frames and outbound answers. A request is admitted while the byte budget is not overdrawn. Answer bytes are charged as they are written, so one large answer delays the next request.
   - Per peer cap on concurrent inbound streams, plus a global cap.
   - Over any limit the server writes one protocol error frame (`ErrRateLimited` or `ErrTooManyStreams`) and closes the stream. Nothing is served after the refusal.
   - Frames over `MaxFrameBytes` are refused before the payload is read and counted as size rejections.
   - Idle peer budgets are dropped. A budget is dropped only when it would be full again by now, so the drop is invisible to the peer.
   - Limits come from `Config.Limits`. Zero fields take the defaults. Negative values, or a per-peer stream cap above the global cap, fail `NewNode`. No CLI flags were added for limits.
2. **GossipSub announcement cap** (`gossip.go`). Each sender has its own announcement bucket, checked before the announcement is decoded or any pull starts. A refused announcement is dropped. Anti-entropy sync covers what it would have said.
3. **Metrics** (`Node.Metrics()`): `RejectedByRate`, `RejectedBySize`, `RejectedByStreams`. Cumulative since the node started.
4. **AutoNAT v2 per-address telemetry** (`transports.go`, `telemetry.go`). `libp2p.EnableAutoNATv2()` is enabled on the host. The node subscribes to `EvtHostReachableAddrsChanged` and writes one `autonat_v2` line per address with result `reachable`, `unreachable` or `unknown`. See Limitations for what libp2p exposes.
5. **`abundance start --telemetry FILE`** (`cmd/abundance/main.go`). Opens the file in append mode and passes it as `Config.Telemetry`. The file is opened before the node and closed after it, so the node's last events are written.
6. **`abundance start --allow-private-relay-addrs`** (`cmd/abundance/main.go`). Default off. Sets `RelayConfig.AllowPrivateAddrs` and prints a lab-only warning to stderr. It only has an effect when the relay service is enabled, because that is where reservation addresses are filtered.

## Changed files

| File | Change |
|---|---|
| `internal/p2p/limits.go` | new: `Limits`, defaults, `Metrics`, token buckets, `budgets` (stream, request, byte and announcement admission) |
| `internal/p2p/limits_test.go` | new: unit tests with a fake clock; flood test; oversize metric test; goroutine-leak test; AutoNAT address mapping test |
| `internal/p2p/serve.go` | `handleStream`: stream cap, per-request admission, oversize counting, byte charging (`countingWriter`) |
| `internal/p2p/gossip.go` | `handleAnnouncement`: announcement admission before decode and pull |
| `internal/p2p/node.go` | `Config.Limits`, `Node.budget`, validation in `NewNode`, `Node.Metrics()` (in limits.go) |
| `internal/p2p/transports.go` | `libp2p.EnableAutoNATv2()` |
| `internal/p2p/telemetry.go` | `StageAutoNATv2`; `startTelemetry` subscribes to both reachability events; `recordReachability`, `addrReachabilityEvents` |
| `cmd/abundance/main.go` | `start`: `--telemetry`, `--allow-private-relay-addrs`, usage line. Nothing else changed. |
| `cmd/abundance/start_flags_test.go` | new: `--telemetry` end-to-end through `run`; flags off by default |
| `docs/verification/R2-B.md` | this report |

`RemoveStreamHandler` in `Node.Close` is unchanged.

## Commands executed

| Command | Result |
|---|---|
| `gofmt -l .` | empty |
| `go vet ./...` | exit 0 (final run). An earlier run failed in `internal/contribute` on another agent's in-progress Windows file; it passed once that agent's change landed |
| `go test -count=1 ./...` | all packages `ok`, including `internal/p2p` (28.0 s) and `cmd/abundance` (16.2 s) |
| `go test -count=5 ./internal/p2p/` (run 1, before the fix below) | FAIL: `TestFloodFromOnePeerIsRateLimitedAndOthersAreServed` |
| `go test -count=5 ./internal/p2p/` (run 2, after the fix) | FAIL once: `TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss` (artifact hash check). The per-run pass count was not captured |
| `go test -count=20 -run Flood ./internal/p2p/` | ok |
| `go test -count=20 -run TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss ./internal/p2p/` | ok (20/20 alone) |
| `go test -count=1 -run 'StartTelemetry' -v ./cmd/abundance/` | both PASS |
| `python -m pytest -q` | 52 passed |

**Fix between run 1 and run 2.** The flood test failed on request 2 with a rate-limit refusal. The cause was in the test, not the limiter: the flooder was a normal node, so its background reconnect and sync loop also reached the server under the same peer ID and spent the same request tokens. The flooder, and the client in the goroutine test, are now quiet nodes (`startNode(..., true)`), which disables that background traffic.

## Tests

- **Limit logic (unit, fake clock):** defaults and rejected config; request burst and refill; independent budgets per peer; byte overdraft delaying the next request; per-peer and global stream caps; idle budgets forgotten only when full; per-sender announcement budget.
- **Flood (integration):** one peer sends 4 requests against a burst of 3. Requests 1–3 are answered, request 4 gets a protocol error containing "sync budget", and the stream closes. `RejectedByRate >= 1`. A second peer's `SyncPeer` on the same server succeeds.
- **Oversize (integration):** a declared 4 MiB frame is refused, and `RejectedBySize == 1`.
- **Goroutines:** after traffic (including a refused flood) and `Close` on both nodes, `runtime.NumGoroutine` returns to within 10 of the starting count within 20 s.
- **Telemetry (unit):** `addrReachabilityEvents` produces one line per address with the right result and reason.
- **CLI:** `--telemetry` on node A, node B dials A, and A's file gets a `"stage":"connection"` JSON line. Without the flag, no telemetry file is created and no lab warning is printed; with `--allow-private-relay-addrs` the warning is printed.

## Evidence

- Flood test, 20 runs: all pass. Peer B served while A is refused, in the same test run.
- Existing tests unchanged, including `TestOversizedFrameIsRejected`, `TestMalformedAndUnknownRequestsAreRefused` and `TestWireCapIsEnforcedOnBothSides`.
- Telemetry file written through the binary entry point, not only through package APIs.

## Security

- Per-peer budgets and the global stream cap bound the work one remote peer can make the sync server do: requests, bytes, concurrent streams and announcement pulls. Refused work is cut off before any DB read or pull.
- Oversize frames are still refused on the declared length, before allocation.
- Enabling AutoNAT v2 makes every node answer AutoNAT v2 dial-back requests from other peers. That costs bandwidth and dial-backs on this node. libp2p applies its own server-side rate limits to this service by default; this change does not tune them.
- `--telemetry` writes peer IDs and remote multiaddrs to a local file. Treat it like `status` output: local, not published by default.
- `--allow-private-relay-addrs` lets a relay advertise loopback and private addresses. It is for lab use only, is off by default, and prints a warning when set.
- No secrets, no network beyond loopback in the tests, no new dependencies (`golang.org/x/time` was not used; the bucket is in-tree).

## Limitations

1. **Per-peer keying.** Budgets are keyed on libp2p peer ID. A peer that creates many IDs gets a budget for each. The only global bound is the stream cap; there is no global request or byte cap.
2. **Byte budget is post-hoc for answers.** Answer bytes are charged after they are written, so a single large answer can overdraw the budget, and the next request is refused until it refills.
3. **AutoNAT v2 coverage.** libp2p exposes AutoNAT v2 results through `EvtHostReachableAddrsChanged`, and that event carries only public IP and DNS addresses. Private and loopback addresses never produce a line. Per-address results from direct `GetReachability` calls are not exposed as events. The telemetry is therefore unit-tested for mapping only; it has not been observed live.
4. **Metrics are not exported.** `Node.Metrics()` is an in-process snapshot. No Prometheus or CLI output yet.
5. **No CLI flags for limits.** `Config.Limits` is only settable from Go.
6. **`--allow-private-relay-addrs` has no observable state.** The flag sets `RelayConfig.AllowPrivateAddrs`, but no test reads it back; the test checks the warning only. It is effective only with the relay service on.
7. **Telemetry file is append-only.** There is no rotation or size cap.
8. **Open flake: `TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss`.** It failed once in the five-run repeat with "artifacts do not hash to their addresses" and passed 20/20 when run alone. I have not reproduced it or found its cause. My change does not alter artifact bytes: the meter only counts, and a refused request stores nothing. I have not proved the flake predates this change. It needs a repeat with a full failure log, for example `go test -count=50 -run ... ./internal/p2p/ > out.txt 2>&1`, and the CAS write path needs checking for a read that races a partial write.
9. **No `-race` run.** CGO is off for the SQLite driver, as in earlier phases.

## Remaining

1. Root-cause the artifact-hash flake above.
2. Export `Metrics` through `status` or the API.
3. Add a CLI or config path for `Limits`, if operators need to tune it.
4. Add a global request or byte cap, and decide whether per-peer keying is enough for the threat model.
5. A live AutoNAT v2 observation needs a non-loopback test network (for example the R2-E netns lab).

## Rollback

- Delete `internal/p2p/limits.go`, `internal/p2p/limits_test.go`, and `cmd/abundance/start_flags_test.go`.
- Revert the `internal/p2p` edits: `serve.go` (`handleStream`, `countingWriter`), `gossip.go` (the admission block in `handleAnnouncement`), `node.go` (`Limits` field, `budget` field, `resolved` call, `budget: newBudgets(...)`), `transports.go` (`EnableAutoNATv2`), `telemetry.go` (`StageAutoNATv2`, the two-subscription loop, `recordReachability`, `addrReachabilityEvents`, the `ma` import).
- Revert the `start` changes in `cmd/abundance/main.go`: the two flags, the usage line, the `AllowPrivateAddrs` line, the telemetry file block, and `Telemetry: telemetry`.
- Delete `docs/verification/R2-B.md`.
