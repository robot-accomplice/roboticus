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

// writeGoroutineLeakDump writes Go 1.27's `goroutineleak` profile: the stacks of
// goroutines that are blocked AND unreachable from any runnable goroutine, which is
// the definition of leaked rather than merely waiting. The plain goroutine dump above
// cannot make that distinction — every blocked goroutine looks identical in it, so a
// leak has to be spotted by a human comparing two dumps over time.
//
// It exists for the class of defect this daemon has actually had: a shutdown drain that
// cancelled before draining, and a WebSocket-reachable sidecar restart that can race
// daemon shutdown (KOP-206 (#454)). Both leave goroutines blocked forever, and both are invisible
// in a single goroutine dump.
//
// TWO PROPERTIES OF THE PROFILE DECIDE HOW THIS IS WIRED, and both are worth stating
// because neither is obvious from the call:
//
//   - It FORCES A FULL GC. runtime/pprof's writeGoroutineLeak calls
//     runtime_goroutineLeakGC() under a lock, because a goroutine only transitions to
//     the leaked state during a leak-detecting collection. This is not a free read of
//     existing state; it is a stop-the-world cost paid on a process that may already be
//     wedged.
//   - Therefore it runs SECOND, after the plain dump is already on disk. On a hung
//     daemon the stacks are the artifact you cannot afford to lose, and a forced GC on a
//     wedged process is exactly the operation most likely to be slow or to hang. Losing
//     the leak profile costs a diagnostic; losing the stacks costs the investigation.
func writeGoroutineLeakDump(dir string) {
	p := pprof.Lookup("goroutineleak")
	if p == nil {
		// Predefined in Go 1.27 and go.mod requires it, so this is unreachable today.
		// It is handled anyway because a nil dereference in the hang-diagnostics path,
		// on a daemon that is already wedged, would destroy the investigation it exists
		// to serve.
		fmt.Fprintf(os.Stderr, "SIGUSR1: goroutineleak profile unavailable in this runtime\n")
		return
	}
	name := filepath.Join(dir, "goroutine-leak-"+time.Now().UTC().Format("20060102-150405")+".txt")
	f, err := os.Create(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "SIGUSR1: could not create goroutine leak dump %q: %v\n", name, err)
		return
	}
	defer func() { _ = f.Close() }()
	// debug=1, NOT 2, and this is the whole point of the file. At debug >= 2
	// runtime/pprof's writeGoroutineLeak abandons leak detection and calls
	// writeGoroutineStacks, which emits EVERY goroutine, leaked or not — a byte-for-byte
	// duplicate of the plain dump written moments earlier, at the price of a forced GC.
	// The leak set exists only on the debug < 2 path. Verified against the Go 1.27 source
	// (runtime/pprof/pprof.go:801) rather than inferred from the profile's name.
	if err := p.WriteTo(f, 1); err != nil {
		fmt.Fprintf(os.Stderr, "SIGUSR1: goroutine leak dump write failed: %v\n", err)
		return
	}
	// The count is the finding. Zero is the healthy answer and is reported rather than
	// stayed silent about, so an operator can tell "no leaks" from "the profile did not run".
	fmt.Fprintf(os.Stderr, "SIGUSR1: wrote goroutine leak profile (%d leaked) to %s\n", p.Count(), name)
	log.Warn().Str("file", name).Int("leaked", p.Count()).
		Msg("SIGUSR1: wrote goroutine leak profile (hang diagnostics, Rule 14)")
}
