package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSingleInspectionRoot_ResolvesFileToParentDir(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "OS.toml")
	if err := os.WriteFile(filePath, []byte("[identity]\nname = \"Duncan\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sess := NewSession("s1", "agent-1", "Duncan")
	sess.SetInspectionTargetRoots([]string{filePath})
	if got := singleInspectionRoot(sess); got != dir {
		t.Fatalf("singleInspectionRoot(%q) = %q, want parent dir %q", filePath, got, dir)
	}

	// Directory root stays unchanged.
	sess.SetInspectionTargetRoots([]string{dir})
	if got := singleInspectionRoot(sess); got != dir {
		t.Fatalf("singleInspectionRoot(%q) = %q, want %q", dir, got, dir)
	}
}
