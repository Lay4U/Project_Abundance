// SPDX-License-Identifier: Apache-2.0

//go:build windows

package contribute

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// killGrace is how long Windows waits between the tree kill and the fallback.
const killGrace = 2 * time.Second

// setProcessGroup has no effect on Windows. The tree is found by parent process
// id when it is killed, using taskkill /T.
func setProcessGroup(cmd *exec.Cmd) {}

// killTree ends the worker and every child it started (taskkill /T /F). If
// taskkill cannot run, only the worker process itself is killed.
func killTree(cmd *exec.Cmd) error {
	taskkill := "taskkill"
	if root := os.Getenv("SYSTEMROOT"); root != "" {
		taskkill = filepath.Join(root, "System32", "taskkill.exe")
	}
	if err := exec.Command(taskkill, "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}
