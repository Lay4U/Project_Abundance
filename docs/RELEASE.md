# Release design (V07-10, design only)

> **Status: DRY-RUN ONLY.** The release dry-run exists (R2-G, see "Dry-run implementation" below): `.github/workflows/release-dryrun.yml`, `scripts/release/build.sh`, `scripts/release/sign_verify.sh`. It is manual (`workflow_dispatch`), creates no tag, no GitHub Release, and no attestation, and uses an ephemeral signing key that is not a release key. **No release has been made.** No `release.yml` exists, and none should be added by an agent. The rest of this document is still a design; every proposal below remains unverified unless the dry-run section says otherwise.

## Dry-run implementation (R2-G)

| Piece | Where | What it does |
|---|---|---|
| Build matrix | `scripts/release/build.sh` | `CGO_ENABLED=0`, `-trimpath -buildvcs=true -ldflags "-s -w -buildid="`, for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64, plus the worker source tarball (`gzip -n`, fixed mtime from the commit time, sorted entries, owner 0). |
| Reproducibility | `build.sh` | Two full builds, each with a fresh `GOCACHE`, compared file by file. Result in `repro-check.txt`. Fails if they differ. |
| SBOM, Go | `build.sh` | One CycloneDX file per target via `cyclonedx-gomod` v1.12.0 (`go run` pinned). The module graph depends on GOOS/GOARCH, so each target has its own SBOM. Timestamps make these files differ between runs, so they are excluded from the reproducibility comparison. |
| SBOM, Python worker | `scripts/release/worker_sbom.py` | Standard library only (`ast` and `hashlib`). The script fails if any module under `worker/abundance_worker` imports something outside `sys.stdlib_module_names` and the package itself. The SBOM lists source files with SHA-256 and declares zero third-party dependencies. `worker/tests` needs pytest and is out of scope for the runtime SBOM. |
| Checksums | `build.sh` | `SHA256SUMS` over `abundance-*` and `sbom-*`, `LC_ALL=C` order. |
| Signature | `scripts/release/sign_verify.sh` | Generates an ephemeral minisign key (`aead.dev/minisign/cmd/minisign@v0.3.0`, unencrypted, in a temp dir), signs `SHA256SUMS`, verifies offline with only the public key, then checks that a one-byte change is rejected. The secret key is deleted on exit. The public key is written as `dryrun-ephemeral-minisign.pub`. |
| Output | `.omc/release-dryrun/` | Gitignored. Uploaded as the `release-dryrun` artifact with 7-day retention. |

Not in the dry-run: a release key, an offline key ceremony, an attested build provenance statement, a published artifact, or an independent verification on a second machine. The owner checklist below still applies before any real release.

SAST runs in `.github/workflows/sast.yml` on push to `main` and on pull requests: gosec v2.30.0, bandit 1.9.4 on `worker/`, and semgrep 1.188.0 with `p/golang`, `p/python`, and `p/secrets`. The gates fail on HIGH (`gosec -severity high`, `bandit -lll`, semgrep `ERROR`). Findings and triage are recorded in `docs/verification/R2-G.md`.

## Principles

1. **Owner-only release.** Only the repository owner approves and publishes a release candidate. Authoring agents, contributors, and CI on pull requests never publish a GitHub Release, change a release setting, or alter account configuration.
2. **Release CI is separate from PR CI.** PR CI (`.github/workflows/ci.yml`) stays `contents: read`, runs on `pull_request` and `push` to `main`, has no secrets, and never runs untrusted code with write permission. Release builds are a different workflow, run by hand, on reviewed tags only.
3. **No claimed SLSA level.** Provenance is generated with an attestation action, but this design does not claim any SLSA build level. A level claim needs an independent review that has not happened.
4. **Works without GitHub.** A release must be verifiable from a mirror or an offline copy. GitHub attestation verification depends on GitHub, so an offline signature path is required as well.
5. **No paid signing service required.** The offline path must work with free tools.
6. **Rollback is documented before release.** Users can return to the previous verified artifact.

## Trigger model (proposal)

- A release build starts only from **manual `workflow_dispatch`** on a **reviewed tag** (for example `v0.1.0-rc1`), entered by the owner.
- The workflow refuses to run unless the tag points at a commit that the owner has reviewed. Proposal: check that the tag is annotated and signed, and that the commit is on `main`. Verify the exact mechanism before implementation.
- The job does not run on `pull_request`, `pull_request_target`, or `push` events, and it does not run on self-hosted runners.
- Permissions are set per job. Only the job that creates the release gets `contents: write` and the attestation permissions it needs. Everything else stays read-only.
- Owner approval is enforced by a protected deployment environment with required reviewers (proposal; GitHub environment protection rules to be verified). The approving reviewer should be the owner, not an agent account.

## Build outputs (proposal)

- Go CLI binaries for the supported platforms, built from the tagged commit with `CGO_ENABLED=0` for portable artifacts. Platforms that have not been run by the project are labelled unverified in the release notes.
- The Python worker as source (it is standard-library only, per CI notes).
- A source archive of the tagged commit.
- `SHA256SUMS`: one line per file, produced by a standard tool, covering every artifact including the SBOM and the offline signature bundle.

## Checksums

- Generate `SHA256SUMS` after all artifacts are built, in a fixed order, with a fixed tool and version recorded in the release notes.
- Publish `SHA256SUMS` with the release and mirror it to the static site or a plain file location.
- Verification by the user: compare each artifact's SHA-256 to `SHA256SUMS` with a standard tool, then check the file's signature (below).

## SBOM (proposal, unverified)

- Candidate tools: `cyclonedx-gomod` (CycloneDX for Go modules) and `syft` (multi-format, including CycloneDX and SPDX). **Neither tool has been run in this repository.** Their current versions, output formats, and flags must be verified before adoption.
- Generate one SBOM per Go binary and one for the Python worker, attach them to the release, and include them in `SHA256SUMS`.
- The SBOM is a list of components, not a vulnerability verdict. Pair it with the govulncheck gate in `scripts/govulncheck_gate.py`.
- No SBOM generation script exists yet. Adding one is part of the release implementation, not this design.

## Provenance attestation (proposal, unverified)

- Use the GitHub attestation action (`actions/attest`, to be pinned by full commit SHA after verifying the current release) to create a signed provenance statement for each artifact in the release build.
- Required permissions for that job only: `id-token: write`, `attestations: write`, and `contents: read`. Verify the exact permission names against the action's current documentation.
- The attestation is evidence of where an artifact was built. It does not prove the code is safe, and it does not by itself give a SLSA level.
- `gh attestation verify` checks attestations through GitHub. It works only while GitHub is reachable.

## Offline signature path (proposal, unverified)

Because GitHub attestations need GitHub, every release also needs a signature that can be checked offline from a mirror or a file copy. Choose one of the following and verify it before implementation:

- **minisign**: a small Ed25519 signing tool. The owner keeps the secret key offline. The public key is published in the repository and on the mirror. Verification needs only the public key and the `minisign` binary. This is the simpler option for an offline check.
- **cosign bundle** (`cosign sign-blob --bundle`, then `cosign verify-blob --bundle`): produces a bundle that includes the signature and certificate or key material. Verify the flags for key-based and offline verification against cosign's current documentation. Keyless signing uses a transparency log and may need network access, so use key-based signing if the goal is offline verification.

Whichever tool is chosen:

- The signing key is held by the owner, not in repository secrets readable by workflows. If a signing key is stored as a secret, it is reachable only by the protected release job.
- The public key and its fingerprint are published in the README or the release notes, and the fingerprint is compared by the user.
- A release is not announced until the signature verifies on a machine that did not build it.

## Verification steps for a user (offline)

1. Download the artifact, `SHA256SUMS`, and the signature bundle from the release or a mirror.
2. Verify the signature on `SHA256SUMS` with the published public key (minisign or cosign, per the release notes).
3. Compare each artifact's SHA-256 to `SHA256SUMS`.
4. Optionally verify the GitHub attestation with `gh attestation verify` when GitHub is reachable.
5. Read the SBOM and the release notes, including the list of unverified platforms.

## Owner approval checklist

Before the owner approves a release candidate:

- [ ] `scripts/check.sh` passes on a clean clone of the tag.
- [ ] CI for the tagged commit has passed, with a recorded run URL.
- [ ] The govulncheck gate passes without any new allowlist entry, or each new entry has a recorded review.
- [ ] `docs/THREAT_MODEL.md` open items are reviewed and the release notes state the open items.
- [ ] An independent security review has been done, or the release is labelled as having none. (V07-09 review is BLOCKED.)
- [ ] `JOIN.md`, `README.md`, `CHANGELOG.md`, `SECURITY.md`, and `docs/STATUS.md` match the actual state, and the release is not described as joinable or live unless it is.
- [ ] Checksums, SBOM, and the offline signature are produced and verified on a second machine.
- [ ] The rollback target is named.

## What agents must not do

- Create, edit, or trigger a release workflow without an explicit owner request.
- Publish a GitHub Release, upload artifacts, or change release or deployment settings.
- Change repository visibility, branch protection, secrets, or account settings.
- Claim that a release is verified, signed, or safe without showing the verification output.

## Rollback (design)

- Keep the previous release and its checksums available.
- A bad release is withdrawn by the owner: mark it as withdrawn in the release notes and in `CHANGELOG.md`, and point users to the previous verified release. Deleting a published artifact is not the same as recalling it from people who already downloaded it.
- Do not change a published tag. Publish a new tag.

## Out of scope for this design

- Any release workflow file (`.github/workflows/release.yml`). The design requires one later, reviewed separately.
- Choosing or buying a signing service.
- Cross-platform installers, package managers, and auto-update. Auto-update is excluded from the prototype scope; updates must be user-approved.
