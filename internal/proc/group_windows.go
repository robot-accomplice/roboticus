//go:build windows

package proc

import (
	"os"
	"os/exec"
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
func killProcessGroup(p *os.Process) error {
	return p.Kill()
}
