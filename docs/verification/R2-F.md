# R2-F — SIMULATED tiny-model smoke (CI Ollama + tiny open model)

SIMULATED tiny-model smoke — not capability evidence; dev split only; held-out answers never used.

## Task

R2-F (see `tasks/V07_ROUND2.md`, row R2-F): run the real-model plumbing on GitHub-hosted `ubuntu-latest` with Ollama and one tiny permissively licensed model. Cover the worker's ollama adapter, then S1-S4 on the collective-eval-v1 dev split through `abundance eval generate` and `eval run`. Label every output as simulated.

## Status

SIMULATED pending CI. The workflow has not run on GitHub yet. Local evidence exists for the `none` path (Windows, Git Bash) and for the ollama path (Windows, local Ollama 0.40.13, not the CI release). Neither is CI evidence.

## Scope

- Ollama pinned to release `v0.40.21` (asset `ollama-linux-amd64.tar.zst`, verified with `gh release view` before use). The script downloads the release `sha256sum.txt`, checks that its line equals the pinned value `cd138f8e…4d7b`, then checks the tarball against it.
- Model `qwen2.5:0.5b` (Apache-2.0). The script records the digest, size, and licence hash from `/api/tags` and `/api/show` in `ollama.json`.
- `ollama serve` on 127.0.0.1:11434 only. The adapter refuses non-loopback URLs.
- `actions/cache` keyed on `ollama-models-${OLLAMA_VERSION}-${MODEL_SMOKE_MODEL}` for `~/.ollama/models`.
- Adapter smoke: `python -m abundance_worker run` on the first two dev items.
- `consent set --adapters <adapter> --approve-campaigns collective-eval-v1 --operator-id model-smoke-ci`, then `eval generate --split dev --arms S1,S2,S3,S4 --budget-tokens 200000`, then `eval run --split dev`.
- Cost is zero. No paid adapter is configured.
- Dev split only. The scripts never open `heldout/` or any held-out answer file.

## Changed files

| File | Change |
|---|---|
| `.github/workflows/model-smoke.yml` (new) | `workflow_dispatch` and weekly cron only; `permissions: contents: read`; `persist-credentials: false`; 40-minute timeout. Pins: checkout, setup-go, upload-artifact (SHAs from `ci.yml` / `netlab.yml`); actions/cache `caa296126883cff596d87d8935842f9db880ef25` (`v6.1.0`, looked up with `gh api repos/actions/cache/releases/latest` and `git/ref/tags/v6.1.0`; no cache pin existed in the repo) |
| `scripts/model_smoke/smoke.sh` (new) | Driver: binary, ollama install and verification, serve, pull, adapter smoke, consent, generate, eval run, summary. `MODEL_SMOKE_ADAPTER=none` skips ollama |
| `scripts/model_smoke/prepare_dataset.py` (new) | First N dev items to a worker dataset; refuses non-dev tasks |
| `scripts/model_smoke/ollama_info.py` (new) | Loopback-only: server version, model digest, licence hash |
| `scripts/model_smoke/summarize.py` (new) | `summary.md` and `summary.json`; every heading carries the SIMULATED label |
| `docs/verification/R2-F.md` (new) | This record |

No Go or Python source under `cmd/`, `internal/`, or `worker/abundance_worker/` was edited. Nothing was committed.

## Commands

```
bash -n scripts/model_smoke/smoke.sh                              -> ok
shellcheck -s bash scripts/model_smoke/smoke.sh                   -> ok (shellcheck-py 0.11.0.1)
ruff check scripts/model_smoke/*.py ; ruff format scripts/model_smoke/*.py -> ok (ruff 0.15.0)
zizmor --no-progress .github/workflows                            -> No findings (zizmor 1.33.1; 1 suppressed, source not identified)
go build -o <scratch>/bin/abundance.exe ./cmd/abundance           -> ok
MODEL_SMOKE_ADAPTER=none MODEL_SMOKE_BIN=<exe> MODEL_SMOKE_OUT=<dir> bash scripts/model_smoke/smoke.sh   -> rc 0, run twice
MODEL_SMOKE_ADAPTER=ollama OLLAMA_BIN=<local ollama.exe> ... bash scripts/model_smoke/smoke.sh          -> rc 0, 74 s
```

## Evidence (local, not CI)

`none` path, run twice: report sha256 `029015375a08f9752e3cc8465bb71a04499a2fd66a89ab925964bcdeb8d9d7af` both times. 192 calls, 0 refused, adapter smoke `succeeded` 2/2.

Ollama path (local Windows Ollama 0.40.13, `qwen2.5:0.5b`, digest `a8b0c515…c67`, size 397,821,319 bytes, licence "Apache License"):

| arm | accuracy (dev, 24 tasks) | pass@k | correct / wrong |
|---|---|---|---|
| S1 | 16.7% | 16.7% | 4 / 20 |
| S2 | 16.7% | 25.0% | 4 / 20 |
| S3 | 12.5% | 33.3% | 3 / 21 |
| S4 | 16.7% | 16.7% | 4 / 20 |

Paired deltas (95% bootstrap CI, 10000 resamples, seed 20261206): S2-S1 0.0 [-16.7, +16.7] pp; S3-S1 -4.2 [-20.8, +12.5] pp; S4-S1 0.0 [-20.8, +20.8] pp; S3-S2 -4.2 [-20.8, +12.5] pp. All McNemar p = 1.0. 192 calls, 0 refused, 14,430 estimated tokens of 200,000, 0 failed. Report sha256 `80d72269…54c4`. Wall time 73 s. Generate 9 s, eval 1 s.

These numbers come from a 0.5B model on 24 dev tasks. They show the plumbing works and say nothing about capability or about S2-S4 benefit.

## Tests

No Go or Python unit tests were added. The R2-D tests cover `eval generate` with the `none` adapter and the fake Ollama.

## Limitations

- **Not run on CI.** The Linux path (tarball download, `zstd` extract, `sudo apt-get` fallback, the ollama server on the runner) is untested. The first real run may fail on those steps.
- **Local ollama test used Ollama 0.40.13 on Windows** (`OLLAMA_BIN`). CI uses 0.40.21 on Linux.
- **Digest pinned by hand.** `OLLAMA_LINUX_AMD64_SHA256` was copied from the v0.40.21 `sha256sum.txt`. It is checked against the downloaded file, not against a second source.
- **Cache save** runs even when the model pull is partial.
- **Token counts are estimates**; adapters report none.
- **Adapter smoke uses two dev items**, so it does not test the full dataset.
- **Known R2-D limits apply**: S3 diversity is a prompt prefix, not a seed; `eval generate` supports dev only.
- **`zizmor` reports one suppressed finding** whose source I did not identify. It is not visible in `model-smoke.yml`.

## Remaining

1. Dispatch `model-smoke` on GitHub, then record the run ID, runtime, and artifact digests here. Status stays SIMULATED until then.
2. Decide whether to raise the 40-minute timeout after the first CI wall time.
3. Replace the ad hoc `OLLAMA_LINUX_AMD64_SHA256` pin with an update procedure when bumping `OLLAMA_VERSION`.

## Rollback

Delete `.github/workflows/model-smoke.yml`, `scripts/model_smoke/`, and `docs/verification/R2-F.md`. Nothing else was changed, so no other file needs reverting.
