// Code organization: test file split by responsibility (~500-line cap).
package plugin

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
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

// ---------- PackPlugin / UnpackPlugin (archive.go) ----------

func TestPackPlugin_NoManifest(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(t.TempDir(), "test.zip")

	err := PackPlugin(dir, output)
	if err == nil {
		t.Error("should fail without manifest")
	}
	if !strings.Contains(err.Error(), "manifest") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPackPlugin_Success(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte("name = \"pack-test\"\nversion = \"1.0.0\""), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "script.sh"), []byte("#!/bin/sh\necho hi"), 0o755)

	output := filepath.Join(t.TempDir(), "plugin.zip")
	err := PackPlugin(dir, output)
	if err != nil {
		t.Fatalf("pack: %v", err)
	}

	// Verify the zip is valid.
	zr, err := zip.OpenReader(output)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()

	names := make(map[string]bool)
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["manifest.toml"] {
		t.Error("zip should contain manifest.toml")
	}
	if !names["script.sh"] {
		t.Error("zip should contain script.sh")
	}
}

func TestPackPlugin_SubDirectories(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte("name: subdir-test\nversion: 1.0.0"), 0o644)
	subDir := filepath.Join(dir, "lib")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(subDir, "helper.py"), []byte("def help(): pass"), 0o644)

	output := filepath.Join(t.TempDir(), "plugin.zip")
	if err := PackPlugin(dir, output); err != nil {
		t.Fatal(err)
	}

	zr, _ := zip.OpenReader(output)
	defer func() { _ = zr.Close() }()

	foundHelper := false
	for _, f := range zr.File {
		if f.Name == "lib/helper.py" {
			foundHelper = true
		}
	}
	if !foundHelper {
		t.Error("zip should include files in subdirectories")
	}
}

func TestUnpackPlugin_Success(t *testing.T) {
	// First create a valid archive.
	srcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "manifest.toml"), []byte("name = \"unpack\"\nversion = \"1\""), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "run.sh"), []byte("#!/bin/sh"), 0o755)

	archivePath := filepath.Join(t.TempDir(), "plugin.zip")
	if err := PackPlugin(srcDir, archivePath); err != nil {
		t.Fatal(err)
	}

	// Now unpack.
	destDir := filepath.Join(t.TempDir(), "unpacked")
	if err := UnpackPlugin(archivePath, destDir); err != nil {
		t.Fatalf("unpack: %v", err)
	}

	// Verify files exist.
	if _, err := os.Stat(filepath.Join(destDir, "manifest.toml")); err != nil {
		t.Error("manifest.toml should exist after unpack")
	}
	if _, err := os.Stat(filepath.Join(destDir, "run.sh")); err != nil {
		t.Error("run.sh should exist after unpack")
	}
}

func TestUnpackPlugin_MissingArchive(t *testing.T) {
	err := UnpackPlugin("/nonexistent/archive.zip", t.TempDir())
	if err == nil {
		t.Error("should fail for nonexistent archive")
	}
}

func TestUnpackPlugin_NoManifestInArchive(t *testing.T) {
	// Create a zip without a manifest.
	archivePath := filepath.Join(t.TempDir(), "bad.zip")
	f, _ := os.Create(archivePath)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("readme.txt")
	_, _ = w.Write([]byte("no manifest here"))
	_ = zw.Close()
	_ = f.Close()

	err := UnpackPlugin(archivePath, t.TempDir())
	if err == nil {
		t.Error("should fail without manifest in archive")
	}
	if !strings.Contains(err.Error(), "manifest") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestUnpackPlugin_ZipSlipPrevention(t *testing.T) {
	// Create a zip with a path traversal entry.
	archivePath := filepath.Join(t.TempDir(), "evil.zip")
	f, _ := os.Create(archivePath)
	zw := zip.NewWriter(f)

	// Add a manifest so it passes the manifest check.
	w, _ := zw.Create("manifest.toml")
	_, _ = w.Write([]byte("name = \"evil\"\nversion = \"1\""))

	// Add a file with path traversal.
	w, _ = zw.Create("../../../etc/evil.txt")
	_, _ = w.Write([]byte("gotcha"))

	_ = zw.Close()
	_ = f.Close()

	destDir := filepath.Join(t.TempDir(), "dest")
	err := UnpackPlugin(archivePath, destDir)
	if err == nil {
		t.Error("should detect zip slip attempt")
	}
	if !strings.Contains(err.Error(), "illegal file path") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestUnpackPlugin_InvalidZip(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "notazip.zip")
	_ = os.WriteFile(archivePath, []byte("this is not a zip file"), 0o644)

	err := UnpackPlugin(archivePath, t.TempDir())
	if err == nil {
		t.Error("should fail for invalid zip")
	}
}

// ---------- hasManifest ----------

func TestHasManifest(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		want     bool
	}{
		{"toml", "manifest.toml", true},
		{"yaml", "manifest.yaml", true},
		{"yml", "manifest.yml", true},
		{"none", "readme.txt", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			_ = os.WriteFile(filepath.Join(dir, tt.filename), []byte("name = \"test\""), 0o644)
			if got := hasManifest(dir); got != tt.want {
				t.Errorf("hasManifest(%s) = %v, want %v", tt.filename, got, tt.want)
			}
		})
	}
}

// ---------- PackPlugin with bad output path ----------

func TestPackPlugin_BadOutputPath(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte("name = \"test\"\nversion = \"1\""), 0o644)

	err := PackPlugin(dir, "/nonexistent/path/output.zip")
	if err == nil {
		t.Error("should fail with bad output path")
	}
}

// ---------- Round-trip: Pack then Unpack then ScanDirectory ----------

func TestPackUnpackScan_RoundTrip(t *testing.T) {
	// Create a plugin dir with manifest and script.
	srcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "manifest.toml"), []byte("name = \"roundtrip\"\nversion = \"2.0.0\"\ndescription = \"round trip test\""), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "greet.sh"), []byte("#!/bin/sh\necho hello"), 0o755)

	// Pack it.
	archivePath := filepath.Join(t.TempDir(), "rt.zip")
	if err := PackPlugin(srcDir, archivePath); err != nil {
		t.Fatal(err)
	}

	// Unpack to a new location.
	destDir := filepath.Join(t.TempDir(), "plugins", "roundtrip")
	if err := UnpackPlugin(archivePath, destDir); err != nil {
		t.Fatal(err)
	}

	// Scan the parent directory.
	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory(filepath.Dir(destDir))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("scan found %d plugins, want 1", n)
	}

	list := reg.List()
	if len(list) != 1 || list[0].Name != "roundtrip" {
		t.Errorf("unexpected plugin list: %v", list)
	}
}
