package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteGoroutineDump pins the hang-diagnostics dump (#6 / Rule 14): it writes a
// non-empty, parseable goroutine stack dump (pprof debug=2 includes the literal
// "goroutine " stack headers) to a timestamped file in the given directory.
func TestWriteGoroutineDump(t *testing.T) {
	dir := t.TempDir()
	writeGoroutineDump(dir)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var dump string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "goroutine-dump-") && strings.HasSuffix(e.Name(), ".txt") {
			dump = filepath.Join(dir, e.Name())
		}
	}
	if dump == "" {
		t.Fatalf("no goroutine-dump-*.txt written to %s", dir)
	}
	body, err := os.ReadFile(dump)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "goroutine ") {
		t.Fatalf("dump %s does not look like a goroutine profile (no 'goroutine ' header)", dump)
	}
}

// TestWriteGoroutineLeakDump pins Go 1.27's goroutineleak profile (KOP-206 (#454) / Rule 14).
//
// The assertion is the "goroutineleak profile: total" header specifically, and that is
// the point rather than a convenience. At debug >= 2 the runtime abandons leak detection
// and writes plain goroutine stacks instead, which would produce a file whose content is
// indistinguishable from the dump written alongside it. A test asserting only "the file
// exists and is non-empty" passes just as happily on that useless duplicate, so it would
// not be testing the feature at all. The header appears only on the leak-detecting path.
//
// What this does NOT prove: that a genuinely leaked goroutine is detected. That needs a
// goroutine made unreachable from any runnable one, which is delicate to construct
// reliably and would risk exactly the flakiness check-test-sleeps.sh exists to prevent.
// The runtime's own tests cover detection; this covers our wiring of it.
func TestWriteGoroutineLeakDump(t *testing.T) {
	dir := t.TempDir()
	writeGoroutineLeakDump(dir)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var dump string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "goroutine-leak-") && strings.HasSuffix(e.Name(), ".txt") {
			dump = filepath.Join(dir, e.Name())
		}
	}
	if dump == "" {
		t.Fatalf("no goroutine-leak-*.txt written to %s", dir)
	}
	body, err := os.ReadFile(dump)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "goroutineleak profile: total") {
		t.Fatalf("dump %s is not a leak profile: expected the debug=1 "+
			"\"goroutineleak profile: total\" header. At debug>=2 the runtime writes plain "+
			"goroutine stacks instead, which is a duplicate of the goroutine dump and carries "+
			"no leak information.\ngot:\n%s", dump, truncateForTest(string(body)))
	}
}

// truncateForTest bounds a failure message so a multi-megabyte stack dump cannot bury
// the assertion that produced it.
func truncateForTest(s string) string {
	const maxLen = 400
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "\n...[truncated]"
}
