// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package contribute

import (
	"os/exec"
	"syscall"
	"time"
)

// killGrace is how long a worker group has to exit after SIGTERM before SIGKILL.
const killGrace = 2 * time.Second

// setProcessGroup starts the worker as the leader of its own process group, so
// a cancel reaches the worker and every child it started.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killTree sends SIGTERM to the whole worker group, then SIGKILL after killGrace.
// The SIGKILL is harmless if the group has already gone (ESRCH).
func killTree(cmd *exec.Cmd) error {
	pgid := cmd.Process.Pid
	if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil {
		return cmd.Process.Kill()
	}
	time.AfterFunc(killGrace, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	return nil
}
