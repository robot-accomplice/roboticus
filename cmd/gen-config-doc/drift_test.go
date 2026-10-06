package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestConfigDocIsNotStale is the DRIFT GATE: it regenerates the config reference in memory and
// byte-compares it to the committed docs/CONFIG.md. A config-struct change (new field, changed
// default, edited doc-comment, new enum value) that is not regenerated fails the build here, so
// the agent's authoritative self-knowledge cannot silently go stale (KOP-92 (#325) keep-current discipline).
func TestConfigDocIsNotStale(t *testing.T) {
	repoRoot := repoRootForTest(t)
	got, err := generate(filepath.Join(repoRoot, "internal", "core"))
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	docPath := filepath.Join(repoRoot, "docs", "CONFIG.md")
	want, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}
	if got == string(want) {
		return
	}
	t.Fatalf("docs/CONFIG.md is STALE relative to the config structs -- run `just gen-config-doc`.\n%s",
		firstDifference(string(want), got))
}

// TestGeneratedConfigDocIsDeterministic guards the drift gate itself: if generation were
// machine-dependent (a raw $HOME, map iteration order), the gate would fail spuriously on CI and
// get disabled. Two runs must be byte-identical.
func TestGeneratedConfigDocIsDeterministic(t *testing.T) {
	coreDir := filepath.Join(repoRootForTest(t), "internal", "core")
	first, err := generate(coreDir)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	second, err := generate(coreDir)
	if err != nil {
		t.Fatalf("generate (2nd): %v", err)
	}
	if first != second {
		t.Fatal("generation is not deterministic: two runs differ")
	}
	if home, herr := os.UserHomeDir(); herr == nil && home != "" && strings.Contains(first, home) {
		t.Errorf("generated doc leaks the builder's home path %q; path defaults must be symbolized", home)
	}
}

// firstDifference reports the first differing line with a little context, so the failure names
// what actually diverged instead of dumping the whole document.
func firstDifference(want, got string) string {
	w := strings.Split(want, "\n")
	g := strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return "first difference at line " + itoa(i+1) + ":\n  committed: " + wl + "\n  generated: " + gl
		}
	}
	return "documents differ in length only"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// repoRootForTest walks up from the test's working dir to the module root.
func repoRootForTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, serr := os.Stat(filepath.Join(dir, "go.mod")); serr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
