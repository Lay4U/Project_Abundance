#!/usr/bin/env bash
# R2-G release DRY-RUN: reproducible cross-build, SBOMs, SHA256SUMS.
#
# Nothing here is published. Output goes to $OUT (default .omc/release-dryrun,
# which is gitignored). Each pass uses a fresh GOCACHE, and two passes are
# compared file-by-file, so the reproducibility result is a real rebuild.
#
# Env overrides: OUT, PYTHON (default: python3, then python).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${OUT:-$ROOT/.omc/release-dryrun}"
# Pinned: verified with `go list -m -versions` (latest at pin time).
CYCLONEDX_GOMOD="github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0"
TARGETS="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64"
PY="${PYTHON:-$(command -v python3 || command -v python)}"

cd "$ROOT"
export CGO_ENABLED=0
export GOFLAGS="-mod=readonly"
# Commit time, so archive mtimes and Go build metadata do not depend on wall clock.
SOURCE_DATE_EPOCH="$(git -C "$ROOT" log -1 --format=%ct)"
export SOURCE_DATE_EPOCH

echo "DRY-RUN release build (not a release, nothing published)"
echo "commit: $(git -C "$ROOT" rev-parse HEAD)  SOURCE_DATE_EPOCH=$SOURCE_DATE_EPOCH"

# build_pass <dir>: binaries for every target plus the worker source tarball.
build_pass() {
  local dir="$1" gocache target goos goarch ext
  gocache="$(mktemp -d)"
  mkdir -p "$dir"
  for target in $TARGETS; do
    goos="${target%/*}"
    goarch="${target#*/}"
    ext=""
    [ "$goos" = "windows" ] && ext=".exe"
    GOCACHE="$gocache" GOOS="$goos" GOARCH="$goarch" \
      go build -trimpath -buildvcs=true -ldflags "-s -w -buildid=" \
      -o "$dir/abundance-$goos-$goarch$ext" ./cmd/abundance
  done
  tar --sort=name --mtime="@$SOURCE_DATE_EPOCH" --owner=0 --group=0 --numeric-owner \
    --mode='u=rw,go=r' --exclude='__pycache__' --exclude='.pytest_cache' \
    -C "$ROOT" -cf - worker | gzip -n -9 > "$dir/abundance-worker-src.tar.gz"
  rm -rf "$gocache"
}

# hash_tree <dir>: sorted sha256 listing of every file, for comparison.
hash_tree() {
  (cd "$1" && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum)
}

PASS_A="$(mktemp -d)"
PASS_B="$(mktemp -d)"
trap 'rm -rf "$PASS_A" "$PASS_B"' EXIT
echo "== pass A"
build_pass "$PASS_A/out"
echo "== pass B (fresh GOCACHE)"
build_pass "$PASS_B/out"

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"
rm -f "$OUT"/abundance-* "$OUT"/sbom-* "$OUT"/SHA256SUMS "$OUT"/repro-check.txt
hash_tree "$PASS_A/out" > "$PASS_A/hashes.txt"
hash_tree "$PASS_B/out" > "$PASS_B/hashes.txt"
if diff -u "$PASS_A/hashes.txt" "$PASS_B/hashes.txt" > "$OUT/repro-check.txt"; then
  echo "REPRODUCIBLE: two independent builds have identical SHA-256 for all $(wc -l < "$PASS_A/hashes.txt" | tr -d ' ') artifacts" | tee -a "$OUT/repro-check.txt"
else
  echo "NOT REPRODUCIBLE: see $OUT/repro-check.txt" >&2
  cat "$OUT/repro-check.txt" >&2
  exit 1
fi
cp "$PASS_A"/out/* "$OUT/"

# SBOM tool is installed once for the host (a GOOS=linux "go run" cannot execute on Windows).
TOOLDIR="$(mktemp -d)"
trap 'rm -rf "$PASS_A" "$PASS_B" "$TOOLDIR"' EXIT
(unset GOOS GOARCH; GOBIN="$TOOLDIR" go install "$CYCLONEDX_GOMOD")
CYCLONEDX_BIN="$TOOLDIR/cyclonedx-gomod"
if [ -f "$CYCLONEDX_BIN.exe" ]; then CYCLONEDX_BIN="$CYCLONEDX_BIN.exe"; fi

# SBOM: one CycloneDX file per Go binary target (module graph depends on GOOS/GOARCH).
for target in $TARGETS; do
  goos="${target%/*}"
  goarch="${target#*/}"
  GOOS="$goos" GOARCH="$goarch" "$CYCLONEDX_BIN" app -json \
    -main cmd/abundance -output "$OUT/sbom-go-$goos-$goarch.cdx.json" .
done

# SBOM: Python worker, stdlib only (see worker_sbom.py for the enforcing check).
"$PY" "$ROOT/scripts/release/worker_sbom.py" "$ROOT/worker" "$OUT/sbom-worker.cdx.json" "$SOURCE_DATE_EPOCH"

# SHA256SUMS over every artifact and SBOM, in C-locale order. Signed by sign_verify.sh.
(cd "$OUT" && printf '%s\n' abundance-* sbom-* | LC_ALL=C sort | xargs sha256sum > SHA256SUMS)
echo "== SHA256SUMS"
cat "$OUT/SHA256SUMS"
(cd "$OUT" && sha256sum -c --quiet SHA256SUMS)
echo "build.sh OK -> $OUT"
