//go:build !windows

package proc

import "os/exec"

// assignChildToJob is a no-op off Windows. Unix reaps supervised children two
// ways already: the per-child context-cancel kill in killOnCancel on graceful
// shutdown, and the process-group SIGKILL in killProcessGroup (see
// group_unix.go). There is no Job Object equivalent to wire.
func assignChildToJob(*exec.Cmd) {}
