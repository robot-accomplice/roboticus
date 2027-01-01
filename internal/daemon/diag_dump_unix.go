//go:build !windows

package daemon

import (
	"os"
	"os/signal"
	"syscall"

	"roboticus/internal/core"
)

// installDiagDumpSignal wires SIGUSR1 to a full goroutine dump (writeGoroutineDump)
// WITHOUT shutting the daemon down. Installed at the very start of daemon.New, before
// any boot phase, so `kill -USR1 <pid>` diagnoses a hang anywhere — including one
// wedged mid-boot, before the service layer's own signal handling exists. SIGUSR1 is
// chosen because the service layer never uses it, so this never interferes with the
// SIGTERM/SIGINT graceful-shutdown path. Unix only (no SIGUSR1 on Windows).
func installDiagDumpSignal(cfg *core.Config) {
	dir := diagDumpDir(cfg)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR1)
	go func() {
		for range ch {
			// Order is load-bearing, not incidental: the stacks are written first
			// because the leak profile forces a full GC, and a forced GC is the
			// operation most likely to stall on the wedged process this signal exists
			// to diagnose. See writeGoroutineLeakDump.
			writeGoroutineDump(dir)
			writeGoroutineLeakDump(dir)
		}
	}()
}
