# R2-E — SIMULATED multi-network lab (Linux netns) and CI workflow

## Task

R2-E from `tasks/V07_ROUND2.md`: a SIMULATED multi-network lab on GitHub-hosted Ubuntu runners. Home networks sit behind NAT routers of five kinds. Each operator is a separate `abundance` process with its own data dir and operator id. Scenarios N1–N7 run on top of it. Results go to JSON and a markdown table, uploaded as a workflow artifact. Context for `docs/verification/V07-04.md` (N1, N3, N5 were BLOCKED there) and `tasks/V07_PLAN.md` NAT delta.

## Commit

Base `e380947`, uncommitted working-tree changes. Nothing was committed.

## Status

**SIMULATED, pending CI run.** The lab has not been executed. This Windows host cannot create network namespaces. Verification here covers syntax, linting, a dry-run of the command flow, and the Go helper build. Results from the lab are not evidence until the `netlab` workflow runs on `ubuntu-latest` and its artifact is inspected.

## Scope

1. `scripts/netns/lab.sh` (new). Builds the topology and runs the scenarios.
   - Internet segment: bridge `brinet` in namespace `lab-inet`, `203.0.113.0/24` (TEST-NET-3). Public nodes: `relay` (`.10`) and `pub` (`.40`, no NAT).
   - Home networks behind routers in `lab-r-*`, LANs in `10.20.N.0/24`:
     - `eim` (endpoint-independent): `MASQUERADE`. `FULLCONENAT` is tried first and used only if the kernel target exists.
     - `prc` / `prb` (port-restricted): `MASQUERADE`, port-preserving. Filtering is conntrack's default, which approximates port-restricted.
     - `sym` (symmetric): `MASQUERADE --random-fully`.
     - `cgn` (double NAT): home `MASQUERADE` in `lab-r-cgn`, then a carrier `lab-carrier` on `100.64.0.0/10` with `MASQUERADE --random-fully`.
     - `late`: a prc-type home that is only started in N6.
   - Each node is a separate `abundance start` process with `--telemetry`, its own data dir, and an operator id set with `consent set --operator-id`.
   - Teardown runs from an `EXIT INT TERM` trap: it stops node processes, deletes namespaces, and removes the work dir unless `LAB_KEEP=1`.
2. Scenarios (all SIMULATED):
   - **N1** connect: 6 operators (pub plus 5 NAT'd homes) start from one campaign seeded on pub. Pass when all reach the same event count within `LAB_SYNC_WAIT`.
   - **N5** per-NAT telemetry, taken from the N1 run after 30 s. One row per node with AutoNAT count, relay reservation, DCUtR attempts and successes, last DCUtR result, and the last connection type to the probe `prb`. Pass means a connection was recorded. The DCUtR rate is reported as data and is not asserted.
   - **N2** founder off: `pub` is killed and its namespace and data dir deleted. `eim` seeds a new campaign, and `prb prc sym cgn` restart with `eim`'s relayed address. Pass when they reach `eim`'s count. Verify here means event count only.
   - **N3** no internet: each node namespace's OUTPUT chain allows only `10/8`, `100.64/10`, `203.0.113/24` and loopback. Probes must fail for TCP to `198.51.100.1:443` and for `getent hosts github.com`. Sync must still work through manual `--peer` addresses.
   - **N4** relay killed: `relay` is stopped and `pub` seeds a second campaign. Pass when homes reach the new count. The fallback is direct to `pub`, because the lab has no second relay.
   - **N6** archive restore: `eim` runs with `archive enable`. After `pub` is deleted, `late` must reach the count and hold at least one file under its `cas`.
   - **N7** partition: G1 = {pub, eim, prc} plus relay; G2 = {sym, cgn, prb}. `iptables` DROP rules on FORWARD and OUTPUT block traffic to the other group's public addresses. Checks during the cut: no leak of G1's or G2's campaign across the cut. After heal, all six nodes must reach the union count.
3. `tests/netlab/seed/main.go` (new). Publishes one campaign into a stopped node's data dir, using the same calls as `seedCampaign` in `tests/netlab/harness_test.go`. The CLI cannot create events, so the lab needs this helper. The existing `tests/netlab` Go tests are unchanged.
4. `.github/workflows/netlab.yml` (new). `workflow_dispatch`, push to `main` filtered to the relevant paths, weekly cron. `permissions: contents: read`. Checkout and setup-go use the same SHAs as `ci.yml`. The artifact upload uses the `upload-artifact` SHA already pinned in another workflow in this repo (`cf430e03…`, v7.0.2), because `ci.yml` has no upload step. `persist-credentials: false`, 30-minute timeout, `sudo -E bash scripts/netns/lab.sh`.
5. Outputs under `LAB_OUT`: `results.jsonl`, `results.json`, `report.md`, per-scenario `logs/` and `telemetry/*.jsonl`, and `<scn>-topology.txt`.

## Changed files

| File | Change |
|---|---|
| `scripts/netns/lab.sh` | new: topology, NAT kinds, N1–N7, reporting, dry-run mode (`LAB_DRY_RUN=1`) |
| `tests/netlab/seed/main.go` | new: campaign seeding helper for stopped nodes |
| `.github/workflows/netlab.yml` | new: simulated lab job |
| `docs/verification/R2-E.md` | new: this report |

No changes to `internal/*`, `cmd/abundance`, `worker/`, or other workflows.

## Commands

| Command | Result |
|---|---|
| `bash -n scripts/netns/lab.sh` | ok |
| `shellcheck -s bash scripts/netns/lab.sh` (shellcheck-py 0.11.0) | clean, no findings |
| `LAB_DRY_RUN=1 LAB_BIN=/x/a LAB_SEED=/x/s bash scripts/netns/lab.sh` | exit 0; 1204 commands printed; every scenario recorded as DRY |
| `gofmt -l tests/netlab/seed` | empty |
| `go vet ./tests/netlab/seed/` | ok |
| `go vet -tags netlab ./tests/netlab/` | ok (unchanged package, checked for breakage) |
| `zizmor --no-progress .github/workflows` (zizmor 1.33.1) | no findings (offline mode; 1 suppressed, pre-existing) |

## Tests

- No new Go unit tests. The seed helper is exercised only by the lab itself.
- Not run: `go test -tags netlab ./tests/netlab/`. Nothing in the existing tests changed, and `go vet` passes.

## Evidence

Only the dry-run and lint results above. The workflow has not run. `Status` stays SIMULATED until a CI artifact exists.

## Security

- Addresses: `10.20.0.0/16`, `100.64.0.0/10` and `203.0.113.0/24` only. The lab namespaces have no route to the host network, and no traffic leaves the runner.
- The workflow has read-only `GITHUB_TOKEN` permissions, no secrets, no `pull_request_target`, and runs only on `push` to main, `workflow_dispatch` and cron.
- The script refuses to run without root (unless dry-run) and deletes its namespaces and work dir on exit.
- `pkill -f` patterns match only the lab's own `--data-dir` paths.

## Limitations

1. **Not run.** Nothing here has been executed on Linux. Expect first-run failures in the topology, in relay reservation, or in the `relay enable` / `consent set` arguments. Those show up as `FAIL`/`bring-up failed` rows, not silent passes.
2. **NAT fidelity.** Types are approximations built from iptables. Linux `MASQUERADE` is port-preserving, so `eim` and `prc` behave alike unless `FULLCONENAT` exists on the runner. The `prc` filtering is conntrack's default, not a true port-restricted rule set. `sym` uses `--random-fully`, which is endpoint-dependent but not identical to a vendor symmetric NAT. The `nat_router` output records which implementation was used (`<scn>-topology.txt`).
3. **AutoNAT.** R2-B reports `EvtHostReachableAddrsChanged` only for public IP and DNS addresses. NAT'd nodes will show zero AutoNAT events, and the report must not read that as a NAT result.
4. **Relay fallback.** The lab has one relay. N4 falls back to direct connection to `pub`, so no relay-to-relay fallback is tested.
5. **Verify.** N2 and N6 check event counts and artifact files only. Signed verdicts (`abundance verify`) are not exercised.
6. **Events per campaign.** The N2 harness in `tests/netlab` waits for 2 events after one campaign, so a campaign may create more than one event. The lab therefore compares against counts read from a reference node rather than assuming 1.
7. **Relay address flag.** `relay` runs with `--allow-private-relay-addrs` (lab-only, R2-B). Relay reservation or `relay enable` behaviour on Linux is unverified.
8. **Sample size.** Six operators, one run per scenario, no repetition. Results are not statistics. The literature baseline (about 70% ±7.1% DCUtR success, arXiv 2510.27500) is context only, and the report says so.
9. **TCP only.** Nodes listen on `/ip4/0.0.0.0/tcp/4001`. QUIC is not tested.
10. **Scenario N3 DNS probe.** `getent hosts github.com` is expected to fail because the namespace has no reachable resolver (its loopback is not the host's systemd-resolved, and external resolver addresses are dropped by the OUTPUT chain). It shows that name resolution is unavailable inside the lab, not that a DNS policy is enforced.

## Remaining

- Run `netlab` on `workflow_dispatch` and inspect `netlab-results` (`report.md`, `results.json`, telemetry).
- Fix whatever fails on first run; re-run until the topology builds and N1 reaches convergence.
- Decide whether to add a second relay to exercise relay fallback (N4).
- Only after several real runs should anyone consider a statistical claim, and even then the status stays SIMULATED.
- Real-network rows (N1, N3, N5 in V07-04) remain BLOCKED until independent operators exist.

## Rollback

Delete `scripts/netns/`, `tests/netlab/seed/`, `.github/workflows/netlab.yml`, and `docs/verification/R2-E.md`. Nothing else in the repository depends on them. `git checkout -- .` is not needed: this change adds new files only.

## Addendum (supervisor, 2026-12-06): first real runs and the fixes they needed

The lab was run end to end on Linux (WSL2 Ubuntu 24.04, kernel 6.6, iproute2 6.1, iptables 1.8.10 nf_tables) with binaries cross-built from the repository, and on the GitHub `netlab` workflow. Each defect below was found by a run and root-caused before it was fixed:

| Symptom | Root cause | Fix |
|---|---|---|
| `Cannot find device "up"` (first CI run) | the carrier uplink interface was named `up`, which `ip` parses as a keyword | renamed to `cgnup` |
| bring-up "listen address not seen" | `start` prints listen addresses once, before any relay reservation, so the `/p2p-circuit` address never appears in the log | `circuit_addr`: wait for the `relay_reservation reserved` telemetry line, then build `<relay>/p2p-circuit/p2p/<id>` |
| peer id mismatch / stale ids on reruns | logs are appended and the first match was read | output directory cleaned per scenario |
| DCUtR never attempted, AutoNAT v2 silent | the "internet" used 203.0.113.0/24 (TEST-NET-3), which go-multiaddr lists as unroutable; go-libp2p hole punching only uses `manet.IsPublicAddr` addresses | internet segment moved to 11.42.0.0/24 inside the isolated namespace (no uplink, nothing leaves the host) |
| DCUtR "protocols not supported" | the DCUtR handler is registered only after a host has an observed public address, which needs 4 distinct observers (`observedaddrs.ActivationThresh`); NAT'd nodes saw 2 | two public observer nodes added; N5 waits for an AutoNAT v2 result, then restarts the probe so relayed connections reopen |
| DCUtR "connection refused" | a bare Linux NAT router answers a stray SYN with RST, which aborts TCP simultaneous open; consumer routers drop it | NAT routers drop unsolicited inbound on the WAN (conntrack ESTABLISHED,RELATED accepted) |
| N7 "leak" | the check compared event counts assuming NAT'd G2 nodes could not sync without the G1 relay; once hole punching worked they synced directly | leak check by campaign membership (`seed -has`, read-only index query) |
| N7 killed | local runner `timeout 600` | local timeout raised; CI job timeout 30 → 50 min |

**Result (SIMULATED, one host, small N):** N1–N7 PASS. DCUtR, per NAT'd node toward the probe: endpoint-independent 2 successes, port-restricted 2, symmetric (`--random-fully`) 0, double NAT behind a symmetric carrier 0; 8 successes in 62 attempts across all pairs. This matches the expected behaviour (port-preserving NAT can be punched, random-port NAT cannot); it is not a success-rate measurement and is not comparable to the ~70% literature figure. Real-network rows N1, N3, N5 remain BLOCKED on independent operators.
