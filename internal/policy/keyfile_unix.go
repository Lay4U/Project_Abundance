// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package policy

import (
	"fmt"
	"os"
)

// checkKeyFilePerms refuses any key file that is group- or world-accessible.
func checkKeyFilePerms(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrKeyFile, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrKeyFile, path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%w: %s has mode %o, run chmod 600", ErrKeyFilePerms, path, fi.Mode().Perm())
	}
	return nil
}
