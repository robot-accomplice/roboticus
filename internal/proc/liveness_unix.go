//go:build !windows

package proc

import (
	"errors"
	"os"
	"syscall"
)

// IsAlive reports whether a process with the given PID is running.
//
// Unix: kill(pid, 0) is the standard liveness check. Signal returns nil when the
// process exists and we can signal it; ESRCH when the PID isn't taken; EPERM when
// the PID is alive but we lack signaling permission (which still means the process
// is running, so we report alive=true). os.FindProcess on Unix never returns an
// error; only the Signal call does.
func IsAlive(pid int) bool {
	// Non-positive PIDs are rejected here rather than passed through, and this guard is deliberately
	// kept even though it is not independently observable today: measured on go1.26/darwin,
	// os.Process.Signal already refuses pid 0 ("process not initialized") and -1 ("process already
	// released"), so removing it changes nothing a test can see. It stays because what it prevents
	// is severe and the behaviour it leans on is not an API contract -- raw kill(0, sig) addresses
	// the CALLER'S ENTIRE PROCESS GROUP, and callers reach this with PID 0 routinely (a launch
	// record written before PIDs were captured). A stdlib error string is not something to bet the
	// daemon's own process group on.
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}
