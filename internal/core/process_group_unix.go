//go:build !windows

package core

import (
	"os/exec"
	"syscall"
)

// configureProcessGroup puts the child in its own process group so a single
// kill can target the whole group — the child plus any grandchildren it spawns
// (e.g. a build tool's compiler/linker subprocesses) — instead of orphaning them.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup sends SIGKILL to the child's whole process group (negative
// pid). Falls back to killing just the child if the group signal fails. Used as
// the cmd.Cancel action so a context timeout/cancel reaps grandchildren too.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}
