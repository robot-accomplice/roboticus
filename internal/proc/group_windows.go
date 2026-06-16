//go:build windows

package proc

import (
	"os"
	"os/exec"
)

// configureProcessGroup is a no-op on Windows; process-group semantics are not
// wired here (Carbonyl's pre-seam Windows path likewise killed only the child).
func configureProcessGroup(cmd *exec.Cmd) {}

// killProcessGroup kills the child process. Windows process-group/job-object
// teardown is not implemented, matching the prior Carbonyl behavior.
func killProcessGroup(p *os.Process) error {
	return p.Kill()
}
