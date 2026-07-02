//go:build !windows

package daemon

import (
	"errors"
	"os"
	"syscall"
)

// processIsAlive reports whether a process with the given PID is running.
//
// Unix: kill(pid, 0) is the standard liveness check. Signal returns nil when the
// process exists and we can signal it; ESRCH when the PID isn't taken; EPERM when
// the PID is alive but we lack signaling permission (which still means the process
// is running, so we report alive=true). os.FindProcess on Unix never returns an
// error; only the Signal call does.
func processIsAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	if errors.Is(err, syscall.EPERM) {
		return true
	}
	return false
}
