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

// runGuard holds the memory cap for one Unix worker run. The address-space
// limit is applied to the child after it starts (see applyMemoryLimit).
type runGuard struct {
	maxMemory int64
}

// newRunGuard records the memory cap. It cannot fail on Unix.
func newRunGuard(maxMemoryBytes int64) (*runGuard, error) {
	return &runGuard{maxMemory: maxMemoryBytes}, nil
}

// attach applies the address-space limit to the started worker.
func (g *runGuard) attach(cmd *exec.Cmd) error {
	return applyMemoryLimit(cmd.Process.Pid, g.maxMemory)
}

// killTree sends SIGTERM to the whole worker group, then SIGKILL after killGrace.
// The SIGKILL is harmless if the group has already gone (ESRCH).
func (g *runGuard) killTree(cmd *exec.Cmd) error {
	pgid := cmd.Process.Pid
	if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil {
		return cmd.Process.Kill()
	}
	time.AfterFunc(killGrace, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	return nil
}

// memoryLimitHit reports a MemoryError in the worker's output after a failure.
// Best effort: the limit is not read back from the OS on Unix.
func (g *runGuard) memoryLimitHit(stderr []byte, failed bool) bool {
	return g.maxMemory > 0 && pythonMemoryError(stderr, failed)
}

// close has nothing to release on Unix.
func (g *runGuard) close() {}
