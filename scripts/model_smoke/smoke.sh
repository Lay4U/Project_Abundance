#!/usr/bin/env bash
# scripts/model_smoke/smoke.sh - R2-F SIMULATED tiny-model smoke.
#
# SIMULATED tiny-model smoke, not capability evidence. Dev split only; held-out
# answers are never read. A 0.5B-parameter model is a plumbing check: it proves
# the adapter, consent, generation and scoring path run end to end, nothing more.
# See docs/verification/R2-F.md.
#
# Steps:
#   1. build-check the abundance binary (passed in via MODEL_SMOKE_BIN, or built here)
#   2. ollama adapter only: download the pinned Linux release, verify its sha256,
#      start `ollama serve` on 127.0.0.1, pull the tiny model, record its digest
#   3. adapter smoke: the worker's `run` command on two dev items
#   4. consent set, then `eval generate` (S1-S4, dev split) and `eval run`
#   5. summary.md and summary.json under $OUT/summary
#
# Usage:
#   bash scripts/model_smoke/smoke.sh
# Environment:
#   MODEL_SMOKE_ADAPTER=ollama|none   default ollama (needs Linux, amd64)
#   MODEL_SMOKE_MODEL=qwen2.5:0.5b    Apache-2.0 model tag, pulled from the Ollama registry
#   MODEL_SMOKE_OUT=DIR               results directory (default ./model-smoke-out)
#   MODEL_SMOKE_BIN=PATH              prebuilt abundance binary (else built here)
#   MODEL_SMOKE_PYTHON=PATH           python interpreter (default python3, then python)
#   MODEL_SMOKE_BUDGET_TOKENS=N       token budget for eval generate (default 200000)
#   OLLAMA_VERSION=vX.Y.Z             pinned Ollama release tag (default v0.40.21)
#   OLLAMA_BIN=PATH                   existing ollama binary; skips the download (local use)
set -euo pipefail

START=$(date +%s)
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
HERE="$ROOT/scripts/model_smoke"
ADAPTER=${MODEL_SMOKE_ADAPTER:-ollama}
MODEL_TAG=${MODEL_SMOKE_MODEL:-qwen2.5:0.5b}
OLLAMA_VERSION=${OLLAMA_VERSION:-v0.40.21}
# Published sha256 of ollama-linux-amd64.tar.zst in release OLLAMA_VERSION (sha256sum.txt).
# The downloaded checksum file must list this exact value, or the run stops.
OLLAMA_LINUX_AMD64_SHA256=cd138f8e33433ad7d5c227859e7dc04f6333e69fb1ad1729da5d972602064d7b
OLLAMA_URL=http://127.0.0.1:11434
BUDGET_TOKENS=${MODEL_SMOKE_BUDGET_TOKENS:-200000}
CAMPAIGN="$ROOT/campaigns/collective-eval-v1"
OLLAMA_PID=""

die() {
  echo "model-smoke: $*" >&2
  exit 1
}

log() {
  echo "model-smoke: $*"
}

cleanup() {
  if [ -n "$OLLAMA_PID" ]; then
    kill "$OLLAMA_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

case "$ADAPTER" in
  ollama | none) ;;
  *) die "MODEL_SMOKE_ADAPTER must be ollama or none, got '$ADAPTER'" ;;
esac

PY=${MODEL_SMOKE_PYTHON:-}
if [ -z "$PY" ]; then
  PY=$(command -v python3 || command -v python || true)
fi
[ -n "$PY" ] || die "no python interpreter found"

WORK=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/model-smoke.XXXXXX")
OUT=${MODEL_SMOKE_OUT:-"$ROOT/model-smoke-out"}
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
DATA="$WORK/data"
mkdir -p "$DATA"

# Worker and Go share one interpreter and worker directory, as `abundance` expects.
export ABUNDANCE_PYTHON="$PY"
export ABUNDANCE_WORKER_DIR="$ROOT/worker"

EXE=""
case "$(uname -s)" in
  MINGW* | MSYS* | CYGWIN*) EXE=.exe ;;
esac

# --- 1. binary -------------------------------------------------------------
BIN=${MODEL_SMOKE_BIN:-}
if [ -z "$BIN" ]; then
  BIN="$WORK/bin/abundance$EXE"
  mkdir -p "$WORK/bin"
  (cd "$ROOT" && CGO_ENABLED=0 go build -o "$BIN" ./cmd/abundance)
fi
[ -x "$BIN" ] || die "abundance binary not found at $BIN"
log "binary: $BIN"

# --- 2. ollama (ollama adapter only) ---------------------------------------
install_ollama() {
  if [ -n "${OLLAMA_BIN:-}" ]; then
    log "using existing ollama binary $OLLAMA_BIN (download skipped)"
    return
  fi
  [ "$(uname -s)" = Linux ] || die "the ollama adapter path installs the Linux release; use MODEL_SMOKE_ADAPTER=none here"
  local base="https://github.com/ollama/ollama/releases/download/$OLLAMA_VERSION"
  local dl="$WORK/ollama-dl"
  local ext="$WORK/ollama"
  mkdir -p "$dl" "$ext"
  curl -fsSL --retry 3 -o "$dl/sha256sum.txt" "$base/sha256sum.txt"
  local listed
  listed=$(awk '{f = $2; sub(/^\*/, "", f); sub(/^\.\//, "", f); if (f == "ollama-linux-amd64.tar.zst") print $1}' "$dl/sha256sum.txt")
  [ "$listed" = "$OLLAMA_LINUX_AMD64_SHA256" ] || die "release checksum for ollama-linux-amd64.tar.zst is '$listed', pinned value differs"
  curl -fsSL --retry 3 -o "$dl/ollama-linux-amd64.tar.zst" "$base/ollama-linux-amd64.tar.zst"
  local actual
  actual=$(sha256sum "$dl/ollama-linux-amd64.tar.zst" | awk '{print $1}')
  [ "$actual" = "$OLLAMA_LINUX_AMD64_SHA256" ] || die "sha256 mismatch for ollama tarball: got $actual"
  command -v zstd >/dev/null 2>&1 || sudo apt-get install -y --no-install-recommends zstd >/dev/null
  zstd -dc "$dl/ollama-linux-amd64.tar.zst" | tar -x -C "$ext"
  OLLAMA_BIN="$ext/bin/ollama"
  [ -x "$OLLAMA_BIN" ] || die "ollama binary missing after extract"
  log "ollama $OLLAMA_VERSION sha256 verified against the pinned release checksum"
}

start_ollama() {
  export OLLAMA_HOST=127.0.0.1:11434
  "$OLLAMA_BIN" serve >"$OUT/ollama-serve.log" 2>&1 &
  OLLAMA_PID=$!

  for _ in $(seq 1 90); do
    if curl -fsS "$OLLAMA_URL/api/version" >/dev/null 2>&1; then
      log "ollama serving on 127.0.0.1:11434"
      return
    fi
    sleep 1
  done
  die "ollama did not answer on 127.0.0.1:11434 (see ollama-serve.log)"
}

ollama_record() {
  "$OLLAMA_BIN" pull "$MODEL_TAG" >"$OUT/ollama-pull.log" 2>&1 || die "ollama pull $MODEL_TAG failed (see ollama-pull.log)"
  "$PY" -I "$HERE/ollama_info.py" --url "$OLLAMA_URL" --model "$MODEL_TAG" --out "$OUT/ollama.json"
}

if [ "$ADAPTER" = ollama ]; then
  install_ollama
  start_ollama
  ollama_record
fi

# --- 3. adapter smoke -------------------------------------------------------
mkdir -p "$OUT/adapter"
"$PY" -I "$HERE/prepare_dataset.py" --campaign "$CAMPAIGN" --out "$OUT/adapter/dataset.jsonl" --count 2
if [ "$ADAPTER" = ollama ]; then
  printf '{"adapter":"ollama","timeout_s":120,"ollama":{"base_url":"%s","model":"%s","max_output_tokens":32}}\n' \
    "$OLLAMA_URL" "$MODEL_TAG" >"$OUT/adapter/config.json"
else
  printf '{"adapter":"none","timeout_s":30}\n' >"$OUT/adapter/config.json"
fi
(cd "$ROOT/worker" && "$PY" -m abundance_worker run \
  --dataset "$OUT/adapter/dataset.jsonl" \
  --config "$OUT/adapter/config.json" \
  --out "$OUT/adapter/result.json" \
  --meta "$OUT/adapter/meta.json")
log "adapter smoke: worker run finished"

# --- 4. consent, generate, eval --------------------------------------------
CONSENT_ARGS=(--adapters "$ADAPTER" --approve-campaigns collective-eval-v1 --operator-id model-smoke-ci)
GEN_ARGS=(--adapter "$ADAPTER")
if [ "$ADAPTER" = ollama ]; then
  CONSENT_ARGS+=(--ollama-url "$OLLAMA_URL" --ollama-model "$MODEL_TAG")
  GEN_ARGS+=(--ollama-url "$OLLAMA_URL" --model "$MODEL_TAG")
fi
"$BIN" consent set --data-dir "$DATA" "${CONSENT_ARGS[@]}" >"$OUT/consent.log"
"$BIN" consent show --data-dir "$DATA" >>"$OUT/consent.log"

T0=$(date +%s)
"$BIN" eval generate --campaign "$CAMPAIGN" --split dev "${GEN_ARGS[@]}" \
  --arms S1,S2,S3,S4 --budget-tokens "$BUDGET_TOKENS" --out "$OUT/generated" \
  --data-dir "$DATA" --timeout-s 120 --max-output-tokens 32 >"$OUT/generate.log" 2>&1 \
  || die "eval generate failed (see generate.log)"
T1=$(date +%s)
"$BIN" eval run --campaign "$CAMPAIGN" --submissions "$OUT/generated" --out "$OUT/eval" --split dev \
  >"$OUT/eval.log" 2>&1 || die "eval run failed (see eval.log)"
T2=$(date +%s)
log "generate $((T1 - T0)) s, eval $((T2 - T1)) s"

# --- 5. summary -------------------------------------------------------------
"$PY" -I "$HERE/summarize.py" --out "$OUT" --adapter "$ADAPTER" \
  --model "$( [ "$ADAPTER" = ollama ] && echo "$MODEL_TAG" || echo none )" \
  --generate-seconds "$((T1 - T0))" --eval-seconds "$((T2 - T1))" \
  --total-seconds "$(($(date +%s) - START))"
log "done: $OUT/summary/summary.md"
