//go:build windows

package proc

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// configureProcessGroup is a no-op on Windows; process-group semantics are not
// wired here (Carbonyl's pre-seam Windows path likewise killed only the child).
// The daemon does have a Windows job-object mechanism (job_windows.go), but
// joining it needs a running child: AssignProcessToJobObject takes a PID, and
// that PID does not exist until after Start returns, while InGroup (group.go)
// is called before Start. So this cannot delegate to that job either - see
// group.go for what a command grouped only through InGroup is left without on
// Windows.
func configureProcessGroup(cmd *exec.Cmd) {}

// killProcessGroup kills the child process. Windows process-group/job-object
// teardown is not implemented here, matching the prior Carbonyl behavior: any
// grandchild the child spawned is not reaped by this call.
//
// A process whose Wait already ran has a CLOSED handle, and TerminateProcess on it reports
// ERROR_INVALID_HANDLE, which Go surfaces as EINVAL rather than os.ErrProcessDone. TurnGroup.Reap
// treats only ErrProcessDone as "already gone, not a failure" (turn_group.go), so without this
// translation every finished-then-reaped process reads as a failed reap on Windows.
func killProcessGroup(p *os.Process) error {
	if err := p.Kill(); err != nil {
		if errors.Is(err, syscall.EINVAL) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}
