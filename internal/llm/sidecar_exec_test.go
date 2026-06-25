package llm

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestEnsureSidecarBinaryExecutable pins the daemon self-heal: a sidecar binary
// shipped without the exec bit is chmod'd to executable on launch (defense-in-depth
// against a stripped bit), reports healed, and a missing binary errors.
func TestEnsureSidecarBinaryExecutable(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "llama-server")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// Windows has no Unix exec bit, so the heal is a no-op: an existing binary
		// reports healed=false/nil, and a missing one still errors.
		if healed, err := EnsureSidecarBinaryExecutable(p); err != nil || healed {
			t.Errorf("windows no-op: healed=%v err=%v, want false/nil", healed, err)
		}
		if _, err := EnsureSidecarBinaryExecutable(filepath.Join(dir, "missing")); err == nil {
			t.Error("missing binary must error")
		}
		return
	}
	healed, err := EnsureSidecarBinaryExecutable(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !healed {
		t.Error("expected healed=true for a non-executable binary")
	}
	if fi, _ := os.Stat(p); fi.Mode()&0o111 == 0 {
		t.Error("binary still not executable after heal")
	}
	if healed, err := EnsureSidecarBinaryExecutable(p); err != nil || healed {
		t.Errorf("already-executable -> healed=%v err=%v, want false/nil", healed, err)
	}
	if _, err := EnsureSidecarBinaryExecutable(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing binary must error")
	}
}
