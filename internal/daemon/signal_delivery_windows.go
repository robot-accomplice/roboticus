//go:build windows

package daemon

import (
	"os"
	"syscall"
)

// deliverSignal delivers a stop signal to proc on Windows. Windows' os.Process.Signal
// supports only os.Kill; syscall.SIGTERM/SIGKILL/SIGINT return "not supported by
// windows", which broke `roboticus daemon stop` entirely (it errored before stopping
// anything). Graceful cross-process shutdown is not available for a plain process on
// Windows (no POSIX signals, and this process is not in a console group we can signal),
// so a terminate/interrupt request maps to TerminateProcess (proc.Kill) — forceful but
// functional. Non-stop signals fall through to Signal and error as before.
//
// NOTE: this stops the daemon PROCESS. Child sidecars (embedder/voice llama-server) are
// not yet grouped in a Windows Job Object, so they can outlive a forceful stop and keep
// their DLLs locked — tracked as a separate hardening item.
func deliverSignal(proc *os.Process, sig syscall.Signal) error {
	switch sig {
	case syscall.SIGTERM, syscall.SIGKILL, syscall.SIGINT:
		return proc.Kill()
	default:
		return proc.Signal(sig)
	}
}
