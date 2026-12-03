//go:build !windows

package proc

import (
	"os"
	"os/exec"
	"syscall"
)

// configureProcessGroup puts the child in its own process group so a single
// kill can target the whole group (the child plus any grandchildren it spawns,
// e.g. a browser's renderer processes).
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// startInGroup starts cmd in its own process group.
func startInGroup(cmd *exec.Cmd) error {
	configureProcessGroup(cmd)
	return cmd.Start()
}

// killProcessGroup sends SIGKILL to the child's entire process group (negative
// pid). Falls back to killing just the child if the group signal fails.
func killProcessGroup(p *os.Process) error {
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err != nil {
		return p.Kill()
	}
	return nil
}
