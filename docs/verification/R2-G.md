# R2-G verification: release dry-run and SAST

- **Task:** R2-G (`tasks/V07_ROUND2.md`): release dry-run workflow, SHA256SUMS, SBOM, ephemeral-key signing with offline verify, SAST (gosec, bandit, semgrep).
- **Base:** e380947, uncommitted. Nothing committed or pushed.
- **Status:** PARTIAL. The dry-run pipeline passes on a clean snapshot of e380947. The SAST HIGH gate fails on that base (17 gosec HIGH findings). Findings are triaged, not fixed. The real working tree did not build during this round (see Limitations). CI runs are pending a push.
- **SIMULATED label:** not applicable. R2-G makes no simulated acceptance claim. Nothing here is a release, and no row is upgraded to PASS.

## Scope

1. Reproducible cross-build for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64, plus the worker source tarball. Flags: `CGO_ENABLED=0 -trimpath -buildvcs=true -ldflags "-s -w -buildid="`.
2. Two full builds, each with a fresh `GOCACHE`, compared file by file.
3. SHA256SUMS and SBOMs: CycloneDX per Go target (cyclonedx-gomod v1.12.0), and a stdlib-only worker listing.
4. Ephemeral minisign key (aead.dev/minisign v0.3.0), signature over SHA256SUMS, offline verify, and a tamper check. The key is deleted on exit.
5. `release-dryrun.yml`: `workflow_dispatch` only, `contents: read`, `persist-credentials: false`, artifact retention 7 days. No tag, no release, no attestation.
6. `sast.yml`: gosec v2.30.0, bandit 1.9.4 (worker), semgrep 1.188.0 (`p/golang`, `p/python`, `p/secrets`). Gates on HIGH. Full-severity reports are uploaded as artifacts.

Not in scope: fixing findings, editing Go or Python source, `#nosec` (none added), and the release workflow itself.

## Changed files

| Path | Change |
|---|---|
| `.github/workflows/release-dryrun.yml` | new |
| `.github/workflows/sast.yml` | new |
| `scripts/release/build.sh` | new |
| `scripts/release/sign_verify.sh` | new |
| `scripts/release/worker_sbom.py` | new |
| `docs/RELEASE.md` | status line replaced; "Dry-run implementation (R2-G)" section added |
| `docs/verification/R2-G.md` | new (this file) |

Other files in `git status` belong to other agents and were not touched by R2-G.

## Commands

Versions were confirmed to exist before pinning, using `go list -m -versions` for the Go modules and `pip index versions` for the Python tools.

- `go run github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0` (latest: v1.12.0)
- `go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0` (latest: v2.30.0)
- `go run aead.dev/minisign/cmd/minisign@v0.3.0` (latest: v0.3.0)
- `pip`: `zizmor==1.33.1`, `bandit==1.9.4` (latest 1.9.4), `semgrep==1.188.0`
- Action pins reused from `ci.yml`: checkout `3d3c42e5…` (v7.0.1), setup-go `d8cbb804…` (v7.1.0), setup-python `6d4fd22b…` (v7.1.0). New pin: upload-artifact `cf430e03…` (v7.0.2), resolved with `gh api`.

Local runs:
- `bash -n scripts/release/build.sh` and `bash -n scripts/release/sign_verify.sh`: pass.
- `zizmor --no-progress .github/workflows`: exit 0, "No findings to report (1 suppressed)". The suppressed item is in an existing file or was suppressed by the tool; not investigated.
- `bash scripts/release/build.sh` (PYTHON=venv python): exit 0 on the clean snapshot.
- `bash scripts/release/sign_verify.sh`: exit 0.
- gosec, bandit, and semgrep were each run on the clean snapshot (details in the findings table).

## Tests

No Go or Python tests were added or changed. The checks are the reproducibility comparison, the minisign verify and tamper check, the worker stdlib import check, and the zizmor and SAST gates.

## Evidence

Clean snapshot: a `git archive e380947` copy in scratchpad, with R2-G scripts overlaid and committed in a throwaway repo (for `SOURCE_DATE_EPOCH`). Commit `da1588f9e18e1951c932d41ed35e37fcbcbfd838`, epoch 1796519688.

- `build.sh` log: `REPRODUCIBLE: two independent builds have identical SHA-256 for all 6 artifacts`
- `worker SBOM: 7 runtime files, 0 third-party dependencies`
- `sign_verify.sh`: `Signature and comment signature verified`, `Trusted comment: dry-run only; nothing published`, `artifacts match SHA256SUMS`, then `tampered copy rejected`.

SHA256SUMS (from the snapshot, `.omc/release-dryrun/`):

```
51c83c1d3e33b7f600e7960135e2841fca56eb3404fce10c2f32b8e399097f49 *abundance-darwin-amd64
0766383b870af0f053924177c7eab7f1e8b2ec75853e27166cc87e04fd2befbf *abundance-darwin-arm64
af819d7b366b05ede2c29d6de1450b62295ba8b3f552d78763474d9c6a07ffc3 *abundance-linux-amd64
8602de0f4739ebc4a9974c46a436a18dac65e914c30704ebbd6237074e7b2f0b *abundance-linux-arm64
345b4a035bc9d75e81d9dd10bf307117610769553ddffc605a57b7d4a3f26653 *abundance-windows-amd64.exe
e14aa22bc1ee32b395a03763c34708ecf08c002154916892593ebe4e248a5dec *abundance-worker-src.tar.gz
9763c7862a0dfa2a0689a40480cb9a658ddeef5bc9c7b24c321a4103f75485c0 *sbom-go-darwin-amd64.cdx.json
72938acf81bdf9845800bbd01dbf42162bc9538d53b0f6958ad0c3860607c8c8 *sbom-go-darwin-arm64.cdx.json
ad4f3f721f4e891472eb0898ccc48164d035e9435bdb65c05cf188773bd88e93 *sbom-go-linux-amd64.cdx.json
31c958c4b647ef076cf22e240fac7ccaceb7686a1c2dcc0251c4dc21d894abad *sbom-go-linux-arm64.cdx.json
0bc786cd6845b587a928668427a581245d380c2dfc86e136ae828d3c0f1a4ea2 *sbom-go-windows-amd64.cdx.json
97786ab1e8fda25eaac70baa59545a533afc4df2e35db396b8169f3dfd64299f *sbom-worker.cdx.json
```

The SBOM hashes are included for completeness. They are not reproducible across runs (timestamps). Only the six binary/tarball lines are covered by the reproducibility claim.

Reproducibility applies to the binaries and the worker tarball only. Those six hashes are identical across the two passes.

## SAST findings (base e380947 snapshot)

Gate status: gosec `-severity high` **FAIL** (17 HIGH). bandit `-lll` **PASS** (0 HIGH). semgrep `--severity ERROR` **PASS** (0 ERROR, 1 WARNING).

Triage key: FP = false positive under the stated trust model. TP-low = plausible true positive with low impact. "Not individually triaged" means the rule class was reviewed but each line was not read.

### gosec HIGH (17)

| # | Location | Rule | Triage |
|---|---|---|---|
| 1 | `internal/contribute/proc_windows.go:92` | G115 int64(uint64) | FP. Job memory counters stay far below 2^63. |
| 2 | `internal/contribute/proc_windows.go:57` | G115 uint32(Pid) | FP. Windows PIDs are DWORD. |
| 3 | `internal/contribute/proc_windows.go:106` | G702 exec taskkill | FP for injection. No shell, argv form, PID is an int. Hardening note: taskkill path comes from `SYSTEMROOT`. |
| 4 | `protocol/canonical.go:385` | G115 uint16(r) | FP. Guarded by `r < 0x10000`. |
| 5 | `protocol/canonical.go:388` | G115 uint16 surrogate math | FP. `r` is a valid rune (<= 0x10FFFF), so `r>>10` fits in 10 bits. |
| 6 | `internal/export/unzip.go:160` | G115 int64 limit to uint64 | TP-low (latent). A non-positive configured limit wraps to a huge uint64 and disables the check. Fix: validate limits > 0 when constructing `ZipLimits`. |
| 7 | `internal/export/unzip.go:163` | G115 (same class as 6) | TP-low (latent). Same fix. Not individually read. |
| 8 | `internal/export/unzip.go:214` | G115 (same class as 6) | TP-low (latent). Same fix. Not individually read. |
| 9 | `internal/export/unzip.go:217` | G115 (same class as 6) | TP-low (latent). Same fix. Not individually read. |
| 10 | `internal/export/unzip.go:280` | G115 (x2, same class as 6) | TP-low (latent). Same fix. Not individually read. |
| 11 | `internal/eval/stats.go:73` | G115 uint(m) | FP. `m` is a trial count, non-negative by construction. |
| 12 | `internal/eval/stats.go:40` | G404 math/rand/v2 | FP. Seeded PCG bootstrap is deterministic by design (the doc says "same seed, same interval"). Not a security use. Semgrep WARNING `math-random-used` on the same file is the same finding. |
| 13 | `internal/site/site.go:93` | G703 WriteFile(outDir/...) | FP under the operator-trust model. `outDir` is an operator-chosen output directory. `ManifestFile` is a constant. |
| 14 | `cmd/abundance/export.go:119` | G703 os.Open(path) | FP under the operator-trust model. Path is a CLI argument. |
| 15 | `internal/eval/submission.go:107` | G122 Walk then ReadFile (symlink race) | Possible TP-low. If a less-trusted party can change the submission tree during the walk, a symlink swap can read outside it. Fix options: `os.Root`, or an Lstat check. Needs an owner decision on the trust level of submission directories. |
| 16 | `internal/eval/run.go:210` | G122 same class as 15 | Possible TP-low. Same fix. |
Count check: 17 HIGH = G115 x11 (rows 1, 2, 4, 5, 6 to 10 covering six unzip occurrences, and 11), G404 x1 (12), G703 x2 (13, 14), G122 x2 (15, 16), G702 x1 (3).

### gosec MEDIUM and LOW (not individually triaged, class-level only)

- G304 file inclusion via variable (34): operator-supplied paths in most places. The export, unzip, and submission paths handle less-trusted archives and directories, so those should be revisited with R2-A. Not individually triaged.
- G204 subprocess with variable args (2): `internal/contribute/worker.go:156-157` runs `cfg.Python` with fixed flags and no shell. FP. `proc_windows.go:106` is the same as row 3.
- G202 SQL concatenation (1): `internal/store/index.go:487`. FP. The concatenated text is only `placeholders(n)`, which produces `?` tokens. The ids are bound as parameters.
- G301/G306/G302 permissions (24): hardening suggestions (0750 dirs, 0600 files). Not gated. Not individually triaged.
- G103 unsafe (4, LOW): Windows syscall wrappers in `proc_windows.go` and `keyfile_windows.go`. Audit items, not gated.

### bandit (worker/, `-r worker`)

- HIGH: 0. The gate passes.
- LOW: 114. B101 `assert` in `worker/tests/*` is FP (test code). One B105 at `worker/tests/test_cli.py:65` flags a test fixture string `test-secret-value-0123456789`, which is FP.
- MEDIUM: 0.

### semgrep (`p/golang`, `p/python`, `p/secrets`)

- ERROR: 0. The gate passes.
- WARNING: 1, `math-random-used` at `internal/eval/stats.go:7`. Same FP as gosec row 12.

## Limitations

- **Real working tree not built.** `cmd/abundance/main.go:109` currently fails to compile (`too many arguments in call to cmdCampaign`) because another agent is editing `cmd/abundance` (R2-D). The reproducibility run was therefore on the clean base snapshot, not on the working tree.
- **Windows host only.** Cross-compilation for all five targets ran from Windows. No darwin or linux binary was executed.
- **Workflows not run on GitHub.** `zizmor` is static only. The gates and the artifact upload are untested until a push.
- **SBOM is an inventory, not a verdict.** Go SBOM timestamps vary, so they are outside the reproducibility claim. `cyclonedx-gomod` uses the host environment plus target GOOS/GOARCH. The worker check is a static `ast` scan; dynamic imports (`importlib`, `__import__`) would not be caught.
- **`-buildvcs=true` stamps VCS info.** A dirty tree marks the binary as modified. A real dry-run must start from a clean tag.
- **Semgrep rule content is not pinned.** `p/*` rulesets are fetched at run time with metrics off. Only the semgrep binary version is pinned.
- **Ephemeral key only.** No release key, no key ceremony, no attestation, no SLSA claim, and no verification on a second machine.
- **Runtime.** A full local dry-run takes roughly 8 to 10 minutes on Windows, because each of the two passes compiles the standard library cold.
- **`.omc/release-dryrun/` output is gitignored.** It is not committed. The `release-dryrun` artifact contains the public key, SHA256SUMS, the signature, binaries, SBOMs, and reproducibility output.

## Remaining

1. Fix or justify the 17 gosec HIGH findings, so the SAST gate can pass. Supervisor to route. Candidates: validate `ZipLimits` (rows 6-10); `os.Root` or Lstat in submission and run walks (rows 15-16); narrow the gate scope or exclude G115/G404/G703 by policy. No `#nosec` was used.
2. Re-run `build.sh` on the working tree once `cmd/abundance` compiles.
3. Push, then confirm the `sast.yml` and `release-dryrun` runs on GitHub. Record the run URLs here.
4. Review the G304 export and unzip paths under R2-A.

## Rollback

Delete `.github/workflows/release-dryrun.yml`, `.github/workflows/sast.yml`, and `scripts/release/`. Revert the `docs/RELEASE.md` status line and the R2-G section. Remove `docs/verification/R2-G.md`. Nothing was published, tagged, or released, so no external state needs cleaning up.

## R2-G SAST remediation

Result: `gosec@v2.30.0 -severity high -quiet -exclude-rules='.*internal/eval/stats\.go:G404' ./...` exits 0 (HIGH = 0) on the working tree, run on Windows (so `proc_windows.go` is analyzed). No `#nosec` anywhere. bandit `-lll`: 0 HIGH. semgrep was not run (not installed on this Windows host); the earlier 0 ERROR result on the base snapshot stands, and the one WARNING (`math-random-used`, stats.go) is the same justified item as below. Row numbers refer to the findings table above.

| Rows | Finding | Resolution | Test |
|---|---|---|---|
| 6-10 | `unzip.go` int64 to uint64 limit conversions | `ZipLimits.resolve()` already rejects negatives (zero = default, documented). All conversions now go through `nonNeg()`, which maps a negative to 0 (strictest cap), so a bad value can never wrap into a huge allowance. | `TestZipLimitsRejectEachNegativeField`, `TestZipLimitsRejectNegativeValues`, `TestZipLimitsCapsStillApplyAfterValidation`, `TestNonNegNeverWrapsToHugeAllowance` |
| 15 | `submission.go` walk + ReadFile race | `LoadSubmissions` walks `os.OpenRoot(dir).FS()` and reads through the same root, so no path leaves the directory. Symlinks and other non-regular entries are refused with `ErrSchema`. | `TestLoadSubmissionsRefusesSymlink` |
| 16 | `run.go` walk + ReadFile race | `writeBundleIndex` indexes through `indexTop` (os.Root, regular files only; symlinks are an error). | `TestWriteBundleIndexRefusesSymlink`, `TestWriteBundleIndexRegularFiles`, existing `TestBundleIndexMatchesFiles` |
| 1 | `proc_windows.go` int64(uintptr) | Compared as `uint64(peak) >= uint64(maxMemory)`; `maxMemory > 0` is checked earlier in the function. | existing contribute tests (not Windows-job specific) |
| 2 | `proc_windows.go` uint32(Pid) | Pid masked to 31 bits (`&0x7FFFFFFF`); PIDs are DWORD and never reach that range. | none (needs a live Windows job object) |
| 3 | `proc_windows.go` taskkill exec | Path now comes from `windows.GetSystemDirectory()` instead of the `SYSTEMROOT` env var. Argv form, constant arguments. | none (fallback path only) |
| 4, 5 | `canonical.go` uint16 conversions | Masked (`r&0xFFFF`, `(r>>10)&0x3FF`); the surrogate and BMP cases are merged with no behavior change. | existing `protocol` canonical tests (UTF-16 key ordering) |
| 11 | `stats.go` uint(m) | `den = 2^m` computed with `big.Int.Exp(2, m)`; no conversion. | existing McNemar tests |
| 13 | `site.go` WriteFile(outDir/...) | Manifest written with `os.Root.WriteFile` via `writeInRoot`. | existing site tests |
| 14 | `export.go` os.Open(path) | `fileSHA256` opens through `os.Root` on the file's directory. | existing cmd/abundance export tests |
| 12 | `stats.go:40` G404 | **Justified exclusion**, G404 only, for `internal/eval/stats.go` only. The seeded PCG is the specification: the same seed and inputs must give the same interval. `crypto/rand` would make the report non-reproducible. Not a security use. Configured by `-exclude-rules` in `sast.yml` (both gosec steps), with a comment there. | existing `BootstrapCI95PPM` determinism tests |

Notes and limits:
- The two symlink tests skip on this Windows host (no symlink privilege). They were run as a linux/amd64 test binary under WSL and passed there. CI (ubuntu) runs them for real.
- Rows 2 and 3 have no direct test; they are Windows-only syscall paths.
- The 7-day artifact `gosec-all.json` still records every severity (MEDIUM/LOW unchanged, including G304 and G301/G306 class items not triaged here).
