#!/usr/bin/env bash
# R2-G release DRY-RUN: sign SHA256SUMS with an EPHEMERAL minisign key, then verify offline.
#
# DRY-RUN. The key is generated in this job, used once, and deleted on exit.
# It is NOT a release key. Nothing is published. The public key is written
# next to the signature only so the verification can be repeated offline.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${OUT:-$ROOT/.omc/release-dryrun}"
# Pinned: verified with `go list -m -versions aead.dev/minisign` (latest at pin time).
MINISIGN_MODULE="aead.dev/minisign/cmd/minisign@v0.3.0"
PUBKEY_NAME="dryrun-ephemeral-minisign.pub"

OUT="$(cd "$OUT" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

minisign() {
  (cd "$ROOT" && go run "$MINISIGN_MODULE" "$@")
}

echo "DRY-RUN signing: ephemeral key generated in this job, NOT a release key, nothing published."

# Unencrypted (-W) ephemeral key, both files inside the private work dir.
minisign -G -W -p "$WORK/ephemeral.pub" -s "$WORK/ephemeral.key" >/dev/null

minisign -S -s "$WORK/ephemeral.key" \
  -c "dry-run ephemeral key, NOT a release key" \
  -t "dry-run only; nothing published" \
  -m "$OUT/SHA256SUMS" -x "$OUT/SHA256SUMS.minisig"

cp "$WORK/ephemeral.pub" "$OUT/$PUBKEY_NAME"

echo "== offline verify (public key + signature only, no network)"
minisign -V -p "$OUT/$PUBKEY_NAME" -m "$OUT/SHA256SUMS" -x "$OUT/SHA256SUMS.minisig"
(cd "$OUT" && sha256sum -c --quiet SHA256SUMS)
echo "artifacts match SHA256SUMS"

echo "== negative check: a one-byte change to SHA256SUMS must fail verification"
cp "$OUT/SHA256SUMS" "$WORK/SHA256SUMS"
printf ' ' >> "$WORK/SHA256SUMS"
if minisign -V -q -p "$OUT/$PUBKEY_NAME" -m "$WORK/SHA256SUMS" -x "$OUT/SHA256SUMS.minisig"; then
  echo "FAIL: tampered SHA256SUMS verified" >&2
  exit 1
fi
echo "tampered copy rejected, as expected"
echo "sign_verify.sh OK (DRY-RUN, ephemeral key, not a release key; key deleted on exit)"
