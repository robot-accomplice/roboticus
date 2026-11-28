package archfitness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// coreFileBaseline is the number of non-test .go files in internal/core.
// KOP-20 shrinks core to config, paths and context IDs. The count may only
// go down: lower this number in the same change that removes a file.
const coreFileBaseline = 107

// checkFileRatchet fails when got is above the baseline (core grew) or below
// it (the baseline is stale and must come down with the change).
func checkFileRatchet(got, baseline int) error {
	switch {
	case got > baseline:
		return fmt.Errorf("internal/core has %d non-test files, baseline %d: move new code to its own package (KOP-20)", got, baseline)
	case got < baseline:
		return fmt.Errorf("internal/core has %d non-test files, baseline %d: lower coreFileBaseline to %d", got, baseline, got)
	}
	return nil
}

// countNonTestGoFiles counts every .go file in dir that is not a _test.go
// file. Build tags are ignored, so the count is the same on every OS.
func countNonTestGoFiles(t *testing.T, dir string) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		if !strings.HasSuffix(f, "_test.go") {
			n++
		}
	}
	return n
}

func TestCoreFileCount(t *testing.T) {
	got := countNonTestGoFiles(t, filepath.Join(repoRoot(), "internal", "core"))
	if err := checkFileRatchet(got, coreFileBaseline); err != nil {
		t.Fatal(err)
	}
}

// TestCoreFileCount_RatchetDetects proves the ratchet can fail in both
// directions, so a green TestCoreFileCount means something.
func TestCoreFileCount_RatchetDetects(t *testing.T) {
	if checkFileRatchet(coreFileBaseline+1, coreFileBaseline) == nil {
		t.Error("ratchet accepted a new core file")
	}
	if checkFileRatchet(coreFileBaseline-1, coreFileBaseline) == nil {
		t.Error("ratchet accepted a stale baseline")
	}
	if err := checkFileRatchet(coreFileBaseline, coreFileBaseline); err != nil {
		t.Errorf("ratchet rejected the baseline: %v", err)
	}
	dir := t.TempDir()
	for _, name := range []string{"a.go", "b.go", "a_test.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := countNonTestGoFiles(t, dir); got != 2 {
		t.Errorf("countNonTestGoFiles = %d, want 2 (test files must not count)", got)
	}
}
