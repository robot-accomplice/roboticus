package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// Diagnostic goroutine-dump-on-signal (#6 crash-capture / Rule 14): a hung daemon
// was previously undiagnosable on this build — the service layer traps the shutdown
// signals (so SIGQUIT does not produce the runtime traceback) and the release binary
// is stripped (no pprof HTTP). installDiagDumpSignal (Unix) wires SIGUSR1 to a full
// goroutine dump that does NOT shut the daemon down, so `kill -USR1 <pid>` captures
// the state of a wedged process — including one hung mid-boot (the gap hit during the
// 2026-06-26 startup-stall RCA, where the only way to see the phase-11 stall was an
// unstripped rebuild + sample).

// diagDumpDir resolves a writable directory for diagnostic dumps — the data dir
// (alongside state.db), which exists by the time the daemon is constructed.
func diagDumpDir(cfg *core.Config) string {
	if cfg != nil && cfg.Database.Path != "" {
		return filepath.Dir(cfg.Database.Path)
	}
	return os.TempDir()
}

// writeGoroutineDump writes a full goroutine stack dump (pprof debug=2) to a
// timestamped file in dir. The path is announced on stderr directly (not via the
// logger) so it is visible even while boot-time log suppression is active and a
// startup hang has not yet restored logging.
func writeGoroutineDump(dir string) {
	name := filepath.Join(dir, "goroutine-dump-"+time.Now().UTC().Format("20060102-150405")+".txt")
	f, err := os.Create(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "SIGUSR1: could not create goroutine dump %q: %v\n", name, err)
		return
	}
	defer func() { _ = f.Close() }()
	if err := pprof.Lookup("goroutine").WriteTo(f, 2); err != nil {
		fmt.Fprintf(os.Stderr, "SIGUSR1: goroutine dump write failed: %v\n", err)
		return
	}
	fmt.Fprintf(os.Stderr, "SIGUSR1: wrote full goroutine dump to %s\n", name)
	log.Warn().Str("file", name).Msg("SIGUSR1: wrote full goroutine dump (hang diagnostics, Rule 14)")
}
