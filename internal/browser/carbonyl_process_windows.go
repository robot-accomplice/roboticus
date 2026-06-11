//go:build windows

package browser

import "os/exec"

func configureCarbonylCommand(cmd *exec.Cmd) {}

func killCarbonylCommand(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
