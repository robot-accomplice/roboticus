package core

// Code organization: test file split by responsibility (~500-line cap).

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog/log"
)

// A controlled-output phase keeps log lines OUT of its output and does not lose them.
//
// THE DEFECT THIS PINS, seen more than once. A CLI command renders a table on stdout while the
// global logger writes stderr, and the two interleave: an ERR line landed inside a benchmark's own
// results table, and before that a per-row diagnostic printed a wall of red through the middle of
// it. A structured report shot through with log lines does not read as "a warning occurred", it
// reads as the application failing.
//
// SuppressLogging is the wrong instrument: it sets the level to Disabled, so a genuine error during
// the phase is destroyed rather than relocated, and the operator gets a clean table and no idea
// anything happened. Both halves are asserted here, because either alone is a different bug.
func TestDivertLoggingToFile_KeepsOutputCleanWithoutLosingLines(t *testing.T) {
	var console bytes.Buffer
	ConfigureLogger(&console, "console")
	t.Cleanup(func() { ConfigureLogger(nil, "console") })

	logPath := filepath.Join(t.TempDir(), "logs", "roboticus.log")
	restore, errorCount := DivertLoggingToFile(logPath)

	log.Error().Str("probe", "one").Msg("something went wrong mid-render")
	log.Warn().Msg("a warning that is not an error")
	restore()

	// 1. The terminal the table was being written to saw nothing.
	if strings.Contains(console.String(), "something went wrong mid-render") {
		t.Fatalf("a log line reached the console during a controlled-output phase:\n%s", console.String())
	}

	// 2. The line still exists, in the file, in full.
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("the diverted log file must exist: %v", err)
	}
	if !strings.Contains(string(raw), "something went wrong mid-render") {
		t.Fatalf("the diverted line was LOST rather than relocated; that is worse than the "+
			"interleaving it was meant to fix:\n%s", raw)
	}

	// 3. The caller can say how many errors happened, once, instead of each line saying so.
	if got := errorCount(); got != 1 {
		t.Fatalf("error count = %d, want 1: a warning must not inflate it and an error must not "+
			"be missed, or the summary line misreports the run", got)
	}

	// 4. Restoring puts the console back.
	console.Reset()
	log.Error().Msg("after restore")
	if !strings.Contains(console.String(), "after restore") {
		t.Fatalf("logging did not return to the console after restore:\n%s", console.String())
	}
}

// An unwritable destination must not fail the command that asked to divert. Output hygiene is an
// improvement, never a precondition.
func TestDivertLoggingToFile_UnwritablePathIsANoOp(t *testing.T) {
	var console bytes.Buffer
	ConfigureLogger(&console, "console")
	t.Cleanup(func() { ConfigureLogger(nil, "console") })

	restore, count := DivertLoggingToFile("")
	if restore == nil || count == nil {
		t.Fatal("an empty path must still return callable values")
	}
	restore()
	if count() != 0 {
		t.Fatal("a no-op divert cannot have counted anything")
	}
}
