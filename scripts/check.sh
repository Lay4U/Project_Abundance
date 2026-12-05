#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# The local gate: formatting, static checks, Go tests, Python tests.
# Exits non-zero on the first failing step. It runs no network access and
# no paid API calls; it is the software build-and-test scope only.
set -euo pipefail

cd "$(dirname "$0")/.."
PYTHON="${PYTHON:-python}"

echo "== gofmt -l ."
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
  echo "$unformatted"
  echo "check.sh: the files above need gofmt" >&2
  exit 1
fi

echo "== go vet ./..."
go vet ./...

echo "== go test -count=1 ./..."
go test -count=1 ./...

echo "== $PYTHON -m pytest -q"
"$PYTHON" -m pytest -q

echo "check.sh: all gates passed"
