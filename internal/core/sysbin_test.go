package core

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveSystemBinary_PrefersAbsoluteSystemPath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin standard paths test")
	}
	// Even with a poisoned PATH pointing to a temp dir, known system binaries
	// must resolve to their canonical absolute locations.
	poisonDir := t.TempDir()
	fakeSysctl := filepath.Join(poisonDir, "sysctl")
	if err := os.WriteFile(fakeSysctl, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write fake sysctl: %v", err)
	}
	t.Setenv("PATH", poisonDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, tc := range []struct {
		name string
		want string
	}{
		{"sysctl", "/usr/sbin/sysctl"},
		{"launchctl", "/bin/launchctl"},
		{"system_profiler", "/usr/sbin/system_profiler"},
		{"open", "/usr/bin/open"},
	} {
		got := ResolveSystemBinary(tc.name)
		if got != tc.want {
			t.Errorf("ResolveSystemBinary(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestResolveSystemBinary_FallsBackToLookPathAndPreservesUnknown(t *testing.T) {
	if got := ResolveSystemBinary("/already/abs/bin"); got != "/already/abs/bin" {
		t.Fatalf("absolute path changed: %q", got)
	}
	if got := ResolveSystemBinary("definitely-not-a-real-binary-kop166"); got != "definitely-not-a-real-binary-kop166" {
		t.Fatalf("unknown binary should return name unchanged, got %q", got)
	}
}
