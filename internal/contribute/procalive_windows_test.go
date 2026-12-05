// SPDX-License-Identifier: Apache-2.0

//go:build windows

package contribute

import (
	"os/exec"
	"strconv"
	"strings"
)

// processAlive asks tasklist whether a process id is still running.
func processAlive(pid int) bool {
	out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/NH").Output()
	return err == nil && strings.Contains(string(out), " "+strconv.Itoa(pid)+" ")
}
