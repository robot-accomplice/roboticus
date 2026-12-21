package llm

import (
	"os"
	"path/filepath"
	"testing"
)

// The artifact probe decides whether a soak runs at all, so what it counts as "present" is
// load-bearing.

// WHY A DANGLING SYMLINK MUST READ AS ABSENT: a .gguf symlink whose target is gone looks exactly
// like a model to `ls` and to any lstat-based check, and the dev instance on the machine this was
// written on carries two of them (pointing at prod models that no longer exist). Counting one as
// present sends a soak into a run whose primary silently falls through to a fallback -- scoring a
// different model than the scorecard names.
func TestArtifactExistsOnDisk_DanglingSymlinkIsAbsent(t *testing.T) {
	dir := t.TempDir()
	resolved := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(resolved, []byte("weights"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	link := filepath.Join(dir, "linked.gguf")
	if err := os.Symlink(resolved, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if !ArtifactExistsOnDisk(link) {
		t.Error("a symlink to a real model must count as present")
	}
	if err := os.Remove(resolved); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if ArtifactExistsOnDisk(link) {
		t.Error("a DANGLING symlink must count as absent: ls shows it, but nothing can load it")
	}
}

// A directory named like a model is not a model. Counting it present would pass the preflight and
// fail at load.
func TestArtifactExistsOnDisk_DirectoryIsNotAnArtifact(t *testing.T) {
	dir := t.TempDir()
	asDir := filepath.Join(dir, "model.gguf")
	if err := os.Mkdir(asDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if ArtifactExistsOnDisk(asDir) {
		t.Error("a directory must never count as a model artifact")
	}
	if ArtifactExistsOnDisk(filepath.Join(dir, "absent.gguf")) {
		t.Error("a missing path must count as absent")
	}
}
