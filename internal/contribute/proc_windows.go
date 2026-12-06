// SPDX-License-Identifier: Apache-2.0

//go:build windows

package contribute

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// killGrace is how long Windows waits between the tree kill and the fallback.
const killGrace = 2 * time.Second

// setProcessGroup has no effect on Windows: the tree is the job object.
func setProcessGroup(cmd *exec.Cmd) {}

// runGuard is the Windows job object for one worker run. The job limits the
// committed memory of the whole tree (JOB_OBJECT_LIMIT_JOB_MEMORY), kills every
// member when the job closes (KILL_ON_JOB_CLOSE) and is the handle a cancel
// terminates. Created before the worker starts, so a cancel never races it.
type runGuard struct {
	job       windows.Handle
	maxMemory int64
}

// newRunGuard creates the job and its limits. maxMemoryBytes of 0 means no memory limit.
func newRunGuard(maxMemoryBytes int64) (*runGuard, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create job object: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if maxMemoryBytes > 0 {
		info.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		info.JobMemoryLimit = uintptr(maxMemoryBytes)
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("set job limits: %w", err)
	}
	return &runGuard{job: job, maxMemory: maxMemoryBytes}, nil
}

// attach assigns the started worker to the job. A worker that is not in the job
// is not limited, so a failure here fails the run (the caller kills the worker).
func (g *runGuard) attach(cmd *exec.Cmd) error {
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid&0x7FFFFFFF))
	if err != nil {
		return fmt.Errorf("open worker process: %w", err)
	}
	defer func() { _ = windows.CloseHandle(proc) }()
	if err := windows.AssignProcessToJobObject(g.job, proc); err != nil {
		return fmt.Errorf("assign worker to job object: %w", err)
	}
	return nil
}

// killTree terminates every process in the job. If the job cannot be
// terminated, taskkill /T is the fallback. The worker process itself is always killed too.
func (g *runGuard) killTree(cmd *exec.Cmd) error {
	if err := windows.TerminateJobObject(g.job, 1); err != nil {
		_ = taskkillTree(cmd.Process.Pid)
	}
	return cmd.Process.Kill()
}

// memoryLimitHit reports whether the run reached its memory cap: the job's peak
// committed memory reached the limit, or the worker printed a Python MemoryError
// after failing. Best effort: the OS does not notify; the peak is read after exit.
func (g *runGuard) memoryLimitHit(stderr []byte, failed bool) bool {
	if g.maxMemory <= 0 {
		return false
	}
	if pythonMemoryError(stderr, failed) {
		return true
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(g.job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return false
	}
	return uint64(info.PeakJobMemoryUsed) >= uint64(g.maxMemory)
}

// close releases the job handle. KILL_ON_JOB_CLOSE ends any member still running.
func (g *runGuard) close() {
	_ = windows.CloseHandle(g.job)
}

// taskkillTree ends a process and its children by parent id (fallback path only).
func taskkillTree(pid int) error {
	taskkill := "taskkill"
	if dir, err := windows.GetSystemDirectory(); err == nil {
		taskkill = filepath.Join(dir, "taskkill.exe")
	}
	return exec.Command(taskkill, "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}
