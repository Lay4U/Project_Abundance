// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !linux

package contribute

// applyMemoryLimit does nothing on macOS and other Unix systems. macOS does not
// enforce RLIMIT_AS, so no address-space cap can be set on a child there. The
// memory cap is validated by consent but not enforced on these systems.
func applyMemoryLimit(pid int, maxBytes int64) error {
	return nil
}
