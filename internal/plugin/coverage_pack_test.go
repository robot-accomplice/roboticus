// Code organization: test file split by responsibility (~500-line cap).
package plugin

import (
	"os"
	"path/filepath"
	"testing"
)

// ---------- FileHash / DirHash ----------

func TestFileHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	_ = os.WriteFile(path, []byte("hello world"), 0o644)

	hash1, err := FileHash(path)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 == "" {
		t.Error("hash should not be empty")
	}

	// Same content = same hash.
	hash2, err := FileHash(path)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash2 {
		t.Error("deterministic hash expected")
	}

	// Different content = different hash.
	_ = os.WriteFile(path, []byte("changed"), 0o644)
	hash3, _ := FileHash(path)
	if hash1 == hash3 {
		t.Error("different content should produce different hash")
	}
}

func TestFileHash_NotFound(t *testing.T) {
	_, err := FileHash("/nonexistent/file")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestDirHash(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("aaa"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.txt"), []byte("bbb"), 0o644)

	hash1, err := DirHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 == "" {
		t.Error("hash should not be empty")
	}

	// Modify a file and hash changes.
	_ = os.WriteFile(filepath.Join(dir, "b.txt"), []byte("changed"), 0o644)
	hash2, _ := DirHash(dir)
	if hash1 == hash2 {
		t.Error("directory hash should change when file content changes")
	}
}

func TestDirHash_NotFound(t *testing.T) {
	_, err := DirHash("/nonexistent/directory")
	if err == nil {
		t.Error("expected error for missing directory")
	}
}

// ---------- ValidateManifest: additional edge cases ----------

func TestValidateManifest_MissingVersion(t *testing.T) {
	m := &Manifest{Name: "ok-name", Version: ""}
	err := ValidateManifest(m)
	if err == nil {
		t.Error("empty version should be rejected")
	}
}

func TestValidateManifest_PathTraversalSlash(t *testing.T) {
	m := &Manifest{Name: "has/slash", Version: "1.0.0"}
	err := ValidateManifest(m)
	if err == nil {
		t.Error("name with slash should be rejected")
	}
}

func TestValidateManifest_InvalidToolName(t *testing.T) {
	m := &Manifest{
		Name:    "good-name",
		Version: "1.0.0",
		Tools:   []ManifestTool{{Name: "bad tool name!"}},
	}
	err := ValidateManifest(m)
	if err == nil {
		t.Error("tool name with spaces and symbols should be rejected")
	}
}

func TestValidateManifest_EmptyToolName(t *testing.T) {
	m := &Manifest{
		Name:    "good-name",
		Version: "1.0.0",
		Tools:   []ManifestTool{{Name: ""}},
	}
	err := ValidateManifest(m)
	if err == nil {
		t.Error("empty tool name should be rejected")
	}
}

func TestValidateManifest_ValidWithTools(t *testing.T) {
	m := &Manifest{
		Name:    "good-plugin",
		Version: "2.0.0",
		Tools:   []ManifestTool{{Name: "valid-tool"}, {Name: "another_tool"}},
	}
	if err := ValidateManifest(m); err != nil {
		t.Errorf("valid manifest rejected: %v", err)
	}
}
