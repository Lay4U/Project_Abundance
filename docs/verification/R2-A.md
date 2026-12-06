# R2-A verification: bundle import hardening and site MIME/license

- **Task:** R2-A from `tasks/V07_ROUND2.md` (export/import hardening; site MIME and license from the manifest).
- **Base commit:** 2f178d1, uncommitted working tree. Nothing is committed.
- **Status:** PASS for the local scope (Windows, go1.26.11). The symlink test for the site is skipped on this host because the process has no symlink privilege. It has not been run on Linux or macOS here; it must run in CI.

## Scope

- `internal/export`: the zip import path (`UnzipBundleWithLimits`, used by `UnzipBundle` with defaults) now refuses hostile archives. The directory `Check`/`Import` path refuses symlinks and non-regular files. The manifest gains an optional `artifact_meta`.
- `internal/site`: each artifact's declared MIME and license come from `artifact_meta` when present and pass the allowlists. Otherwise `application/octet-stream` and a null license, as before. `Options.ZipLimits` is passed through to the extraction.
- Not in scope and not touched: `internal/p2p`, `internal/contribute`, `internal/state`, `cmd/abundance`, `worker/`.

## Changed files

- `internal/export/unzip.go` (new): sentinel errors, `ZipLimits` with defaults, `UnzipBundleWithLimits`, header checks (`checkEntries`, `checkType`, `checkName`, `ratioExceeded`), streaming extraction with `io.LimitReader` and an `entryGuard` that counts real bytes.
- `internal/export/unzip_test.go` (new): table tests for each refusal, legitimate bundles, the real-symlink directory test.
- `internal/export/zip.go`: old `UnzipBundle`, `extractMember`, `allowedMember` and `maxMemberBytes` removed (moved to `unzip.go`). `ZipDir` unchanged.
- `internal/export/export.go`: `Manifest.ArtifactMeta` and `ArtifactMeta` type (omitempty, so existing manifests and digests are unchanged); `ReadManifest` rejects `artifact_meta` keys that are not listed artifacts; `bundleFiles` refuses symlinks (`ErrSymlinkEntry`) and non-regular files (`ErrNonRegularEntry`).
- `internal/site/artifacts.go`: `allowedLicenses`, `ErrMIMENotAllowed`, `ErrLicenseNotAllowed`, `artifactType`, per-artifact type validated in the pre-write pass.
- `internal/site/site.go`: `Options.ZipLimits`, `openBundle` takes limits, uses `UnzipBundleWithLimits`.
- `internal/site/artifacts_test.go`: the symlink test now skips only on Windows (with reason); on other systems a failed `os.Symlink` fails the test. No assertion changed.
- `internal/site/site_meta_test.go` (new): manifest MIME/license applied, defaults, allowlist refusals with no output written, unlisted-hash metadata refused, zip limit option honored.

## Defaults (configurable through `export.ZipLimits`; zero field = default)

| Limit | Default | Error |
|---|---|---|
| entries in zip | 10,000 | `ErrTooManyEntries` |
| path segments | 2 (`artifacts/<sha256>`) | `ErrNestingTooDeep` |
| uncompressed bytes per entry | 256 MiB | `ErrEntryTooLarge` |
| uncompressed bytes total | 1 GiB | `ErrTotalTooLarge` |
| uncompressed / compressed ratio | 100 (checked above 1 MiB) | `ErrCompressionRatio` |

Other sentinels: `ErrUnsafePath` (absolute, drive letter, backslash, NUL, empty, `.`, `..`, or not a bundle member name), `ErrDuplicateEntry` (compared case-folded), `ErrSymlinkEntry`, `ErrNonRegularEntry` (directories, pipes and the rest), `ErrSizeMismatch` (data does not match the header).

Order of checks: all headers are checked before any byte is written (duplicates, type, name, nesting, declared sizes, declared ratio). Extraction then streams each entry through an `entryGuard` that counts the bytes actually produced against the per-entry and remaining total budgets, and checks the ratio as it goes. Files are created with `O_EXCL`, and a refused entry is removed.

## Commands executed

- `gofmt -l .` (see Gates below)
- `go vet ./...`
- `go test -count=1 ./internal/export/ ./internal/site/` and `go test -count=1 -run 'Unzip|Zip|Roundtrip|Symlink' ./internal/export/`
- `go test -count=1 -v ./internal/site/`
- `go test -count=1 ./...` (full run; contribute and p2p results below)
- `go test -count=1 ./internal/contribute/ ./internal/p2p/` (rerun)
- `python -m pytest -q`

## Tests

Package `internal/export`: all pass, with `TestCheckRefusesSymlinkInBundleDirectory` skipped on this Windows host (no symlink privilege; the reason is printed). New test coverage:

- Zip bombs: 2 MiB of zeros (ratio about 1000:1, refused by `ErrCompressionRatio`); a lowered ratio limit on repetitive text; 256 MiB default not needed for the tests because limits are set small.
- Many entries: `ErrTooManyEntries`.
- Oversize single entry (declared): `ErrEntryTooLarge`.
- Header lies: declared 10 bytes with 4 KiB actual, and declared 4 with 16 actual (`ErrSizeMismatch`); declared 900 with 5 actual (`ErrSizeMismatch`, from the zip reader's truncation).
- Total size: `ErrTotalTooLarge`.
- Traversal and name variants (17 cases, including `../`, `a/../../`, `/abs`, `C:/`, `C:x`, `d:\`, backslashes, `//`, `./`, `nul` byte): `ErrUnsafePath`.
- Nesting: `artifacts/x/y/<hash>`: `ErrNestingTooDeep`.
- Duplicates: exact, and case-folded for artifact hashes and the manifest name: `ErrDuplicateEntry`.
- Symlink entries (manifest and artifact): `ErrSymlinkEntry`. These are zip header modes, so they run on every OS with no privilege.
- Named pipe and directory entries: `ErrNonRegularEntry`.
- Legitimate bundles still pass: a 3 MiB random artifact (ratio about 1), a real export zipped with `ZipDir`, unzipped, and checked with `Check`. The existing `TestUnzipBundleRefusesAnythingThatIsNotABundleMember` and all other existing tests are unchanged.

Package `internal/site`: all pass. All tests in the package pass except one skip (`TestBuildRefusesSymlinkedArtifact`, Windows privilege).

## Gates

- `gofmt -l .`: **not empty on this checkout.** It lists `internal/contribute/proc_unix.go` and `internal/contribute/worker.go`, which are owned by another agent (R2-C). None of my files are listed.
- `go vet ./...`: clean (no output).
- `go test -count=1 ./...`:
  - pass: `cmd/abundance`, `internal/api`, `internal/eval`, `internal/export`, `internal/metrics`, `internal/participate`, `internal/policy`, `internal/site`, `internal/state`, `internal/store`, `internal/sync`, `protocol`.
  - `internal/p2p`: `TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss` failed once (artifacts do not hash to addresses). It passed on rerun. This is in another agent's package.
  - `internal/contribute`: fails in `cancel_test.go` (`TestPaidTimeoutSettlesTheReservationAsUnknown`, `TestRuntimeLimitKillsTheWorkerProcessTree`). The tests cannot open `abundance_worker\pids.txt`. It failed on both runs. It is not in my packages. `contribute_test.go` imports `internal/export`, but the failing assertions do not touch it. Owned by R2-C; not fixed here.
- `python -m pytest -q`: **52 passed**.

## Evidence

- Entry checks and their failure order are in `internal/export/unzip.go` (`checkEntries`, `checkType`, `checkName`). Streaming enforcement is `entryGuard.Read`.
- `artifact_meta` is covered by the manifest digest and signature when the manifest is signed, because the canonical body includes it. Without that, the digest is recomputed by export, so an unsigned bundle's metadata is only as trustworthy as the unsigned manifest.
- Site output for a refused artifact or license is checked by `assertNoOutput` (no `index.html`, no copies).

## Security

- Zip bomb: the header is checked first; actual bytes are counted as they are read; the ratio is enforced while streaming; output is removed on refusal.
- Traversal and Windows tricks: absolute, drive letter, backslash, NUL, `..`, and case-folded duplicates are refused. Extraction only writes the three bundle member shapes, and never overwrites (`O_EXCL`).
- Symlinks and special files are refused in zips and in directory bundles (`Check`), so a symlinked artifact cannot be read through the bundle.
- The site never renders a type it did not allowlist. `text/html` and script types are refused, and an unvetted license is refused rather than shown.

## Limitations

- **Symlink site test not run on Linux/macOS here.** `TestBuildRefusesSymlinkedArtifact` and `TestCheckRefusesSymlinkInBundleDirectory` run there, and must be confirmed in CI. On Windows they skip (the second one only on Windows, with reason).
- **Ratio uses the header's compressed size** as the denominator, and actual output as the numerator. A header that understates the compressed size only changes which check fires; the output is still bounded by the per-entry and total budgets.
- **Legitimate highly repetitive artifacts** (for example, a 2 MiB text file of one repeated line) will be refused by the ratio limit of 100. Raise `ZipLimits.MaxRatio` for such bundles. There is no CLI flag for this (`cmd/abundance` is not in scope).
- **Campaign-level license is not used.** The task allowed "campaign metadata", but license values inside campaign events are not read. Only `manifest.artifact_meta` is. The license allowlist is short (CC0-1.0, CC-BY-4.0, CC-BY-SA-4.0, MIT, Apache-2.0, ODbL-1.0) and is set in code.
- **Unsigned manifests** carry `artifact_meta` without authentication, as every unsigned manifest field does.
- **Not fuzzed.** The tests are table tests with generated archives. No fuzz target was added.
- **Directory bundles:** `Check` now refuses symlinks. Any existing bundle directory that contains a symlink will fail `Check`. Export does not write symlinks, so this affects only hand-modified bundles.
- Defaults are not exposed as CLI flags. The `site build` command does not yet expose `ZipLimits`.

## Remaining

- Run `TestBuildRefusesSymlinkedArtifact` and `TestCheckRefusesSymlinkInBundleDirectory` on Linux and macOS CI.
- R2-C (contribute) to fix the Windows pids failures, and to run `gofmt -w` on its two files.
- Decide whether `site build` should expose `--zip-max-entries` / ratio flags; this needs a `cmd/abundance` change, which is out of scope for R2-A.
- Map campaign-event license to artifacts only if the protocol defines that field; for now it is not mapped.

## Rollback

- Revert `internal/export/unzip.go` (delete), `internal/export/unzip_test.go` (delete), and restore `internal/export/zip.go` (re-add the removed `UnzipBundle`, `extractMember`, `allowedMember`, `artifactName`, `maxMemberBytes`) and `internal/export/export.go` (remove `ArtifactMeta`, its check in `ReadManifest`, the `slices` import, and the symlink/non-regular checks in `bundleFiles`).
- Revert `internal/site/artifacts.go`, `site.go`, `artifacts_test.go`, and delete `internal/site/site_meta_test.go`.
- Git: `git checkout -- internal/export/export.go internal/export/zip.go internal/site/artifacts.go internal/site/site.go internal/site/artifacts_test.go` plus `rm internal/export/unzip.go internal/export/unzip_test.go internal/site/site_meta_test.go`. Do this only if the other R2 agents' edits to those paths are not needed; these files are R2-A's.
- Previously built site directories can be deleted; nothing else depends on the new `artifacts.json` fields beyond their existing shape.
