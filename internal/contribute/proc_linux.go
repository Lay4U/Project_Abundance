// SPDX-License-Identifier: Apache-2.0

//go:build linux

package contribute

import "golang.org/x/sys/unix"

// applyMemoryLimit sets RLIMIT_AS (address space) of the running worker with
// prlimit(2). It is applied just after start, so allocations made in the first
// milliseconds of interpreter startup are not capped: a documented limitation.
func applyMemoryLimit(pid int, maxBytes int64) error {
	if maxBytes <= 0 {
		return nil
	}
	lim := unix.Rlimit{Cur: uint64(maxBytes), Max: uint64(maxBytes)}
	return unix.Prlimit(pid, unix.RLIMIT_AS, &lim, nil)
}
