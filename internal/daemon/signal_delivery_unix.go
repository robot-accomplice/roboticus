//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

// deliverSignal sends a POSIX signal to proc — SIGTERM for a graceful stop, SIGKILL to
// force. The daemon-stop path relies on real signal semantics here; the Windows build
// provides a TerminateProcess fallback because Windows has no POSIX signals.
func deliverSignal(proc *os.Process, sig syscall.Signal) error {
	return proc.Signal(sig)
}
