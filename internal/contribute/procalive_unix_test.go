// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package contribute

import "syscall"

// processAlive reports whether a process id still names a live process.
func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
