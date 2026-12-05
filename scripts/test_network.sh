#!/usr/bin/env bash
# Runs the V07-04 loopback multi-process lab (tests/netlab).
#
# Every node is a separate `abundance` process with its own data dir, listening on
# 127.0.0.1 with an OS-chosen port. Nothing leaves the machine, and no firewall or
# router is touched. Passing results here do NOT replace real multi-operator,
# multi-network tests (N1, N3, N5, and real N2/N4/N6/N7); see
# docs/verification/V07-04.md.
#
# usage:
#   scripts/test_network.sh            run all four scenarios (about 1 minute)
#   scripts/test_network.sh -short     skip them (the netlab tests call t.Skip)
#   NETLAB_OUT=DIR scripts/test_network.sh   also write per-scenario JSON to DIR
set -euo pipefail

cd "$(dirname "$0")/.."

out="${NETLAB_OUT:-}"
if [ -n "$out" ]; then
	mkdir -p "$out"
	export NETLAB_OUT="$out"
fi

# Vet the tagged files too; the plain gate (go vet ./...) does not see them.
go vet -tags netlab ./tests/netlab/
go test -tags netlab -count=1 -v -timeout 15m ./tests/netlab/ "$@"
