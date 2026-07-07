package updatecmd

import (
	"os"
	"path/filepath"
	"testing"
)

// installPathDrifted must compare by file IDENTITY, not path string — so the same real
// file reached via a different path (hardlink here; a case-only difference on Windows in
// the field) is NOT reported as drift, while genuinely different files ARE. Missing paths
// must not false-alarm.
func TestInstallPathDrifted(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(dir, "a-link")
	if err := os.Link(a, linked); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		rec, exe string
		want     bool
	}{
		{"empty-recorded", "", a, false},
		{"empty-exec", a, "", false},
		{"identical-string", a, a, false},
		{"same-file-different-path", a, linked, false}, // SameFile identity → not drifted
		{"different-files", a, b, true},
		{"recorded-missing", filepath.Join(dir, "nope"), a, false}, // Stat fails → no false alarm
	}
	for _, c := range cases {
		if got := installPathDrifted(c.rec, c.exe); got != c.want {
			t.Errorf("%s: installPathDrifted(%q, %q) = %v, want %v", c.name, c.rec, c.exe, got, c.want)
		}
	}
}
