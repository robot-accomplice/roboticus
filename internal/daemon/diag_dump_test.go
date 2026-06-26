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
