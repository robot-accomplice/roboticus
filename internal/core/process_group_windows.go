//go:build windows

package core

import "os/exec"

// configureProcessGroup is a no-op on Windows: process-group semantics differ
// (job objects), and the existing sandbox path handles Windows containment. The
// context-cancel still kills the direct child via killProcessGroup below.
func configureProcessGroup(cmd *exec.Cmd) {}

// killProcessGroup kills the child process on Windows. (Grandchild reaping via
// job objects is handled by the sandbox layer where it applies.)
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
