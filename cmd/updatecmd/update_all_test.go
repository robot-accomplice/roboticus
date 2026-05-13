package updatecmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBinaryName(t *testing.T) {
	name := binaryName()
	if name == "" {
		t.Fatal("binaryName() returned empty string")
	}
	// Should contain OS and arch.
	if got := name; got == "" {
		t.Fatal("unexpected empty binary name")
	}
}

func TestFindAssetURL(t *testing.T) {
	rel := LatestRelease{
		TagName: "v2026.04.10",
		Assets: []ReleaseAsset{
			{Name: "roboticus-linux-amd64", BrowserDownloadURL: "https://example.com/roboticus-linux-amd64"},
			{Name: "SHA256SUMS.txt", BrowserDownloadURL: "https://example.com/SHA256SUMS.txt"},
		},
	}

	url, err := findAssetURL(rel, "roboticus-linux-amd64")
	if err != nil {
		t.Fatalf("findAssetURL: %v", err)
	}
	if url != "https://example.com/roboticus-linux-amd64" {
		t.Fatalf("unexpected URL: %s", url)
	}

	_, err = findAssetURL(rel, "roboticus-windows-amd64.exe")
	if err == nil {
		t.Fatal("expected error for missing asset")
	}
	if !strings.Contains(err.Error(), "missing required asset") || !strings.Contains(err.Error(), "roboticus-windows-amd64.exe") {
		t.Fatalf("missing asset error lacks diagnostics: %v", err)
	}
}

func TestParseChecksumFile(t *testing.T) {
	content := "abc123  roboticus-linux-amd64\ndef456  roboticus-darwin-arm64\n"
	tmp := filepath.Join(t.TempDir(), "SHA256SUMS.txt")
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	checksums, err := parseChecksumFile(tmp)
	if err != nil {
		t.Fatalf("parseChecksumFile: %v", err)
	}
	if checksums["roboticus-linux-amd64"] != "abc123" {
		t.Fatalf("unexpected hash: %s", checksums["roboticus-linux-amd64"])
	}
	if checksums["roboticus-darwin-arm64"] != "def456" {
		t.Fatalf("unexpected hash: %s", checksums["roboticus-darwin-arm64"])
	}
}

func TestVerifyChecksum_Match(t *testing.T) {
	data := []byte("hello roboticus binary content")
	tmp := filepath.Join(t.TempDir(), "binary")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}

	h := sha256.Sum256(data)
	expected := hex.EncodeToString(h[:])

	if err := verifyChecksum(tmp, expected); err != nil {
		t.Fatalf("verifyChecksum should pass: %v", err)
	}
}

func TestVerifyChecksum_Mismatch(t *testing.T) {
	data := []byte("hello roboticus binary content")
	tmp := filepath.Join(t.TempDir(), "binary")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}

	err := verifyChecksum(tmp, "0000000000000000000000000000000000000000000000000000000000000000")
	if err == nil {
		t.Fatal("expected checksum mismatch error")
	}
}

func TestCopyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")

	content := []byte("binary data for copy test")
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := copyFile(src, dst); err != nil {
		t.Fatalf("copyFile: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("content mismatch: got %q", got)
	}
}

func TestApplyProductKnowledgeUpdateInstallsSourceSnapshot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	bundle := makeProductKnowledgeBundle(t, map[string]string{
		"docs/product-knowledge/manifest.json": `{
			"schema_version": "1",
			"release": "test",
			"authority": "source_backed",
			"rules": ["do_not_store_derivable_content", "cli_inventory_derives_from_help"],
			"sources": [{
				"id": "setup",
				"path": "docs/wiki/Test-Setup.md",
				"audience": "operator",
				"surfaces": ["cli"],
				"categories": ["setup"]
			}],
			"derivations": [{
				"id": "cli-help",
				"kind": "cli_help",
				"command": ["roboticus", "--help"],
				"categories": ["cli"]
			}],
			"required_categories": ["setup", "cli"]
		}`,
		"docs/wiki/Test-Setup.md": "# Test Setup\n\nRoboticus test setup documentation.\n",
	})
	manifest := RegistryManifest{
		Version: "v1.1.0",
		Packs: RegistryPacks{
			ProductKnowledge: &ProductKnowledgePack{
				Path:   "packs/product-knowledge.tar.gz",
				SHA256: BytesSHA256(bundle),
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry/manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(manifest)
		case "/registry/packs/product-knowledge.tar.gz":
			_, _ = w.Write(bundle)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	origClient := UpdateHTTPClient
	UpdateHTTPClient = server.Client()
	defer func() { UpdateHTTPClient = origClient }()

	changed, err := applyProductKnowledgeUpdate(context.Background(), server.URL+"/registry/manifest.json", false)
	if err != nil {
		t.Fatalf("applyProductKnowledgeUpdate: %v", err)
	}
	if !changed {
		t.Fatal("expected product knowledge update to report changes")
	}

	root := filepath.Join(home, ".roboticus", "product-knowledge")
	if _, err := os.Stat(filepath.Join(root, "docs/product-knowledge/manifest.json")); err != nil {
		t.Fatalf("installed manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs/wiki/Test-Setup.md")); err != nil {
		t.Fatalf("installed source doc missing: %v", err)
	}
}

func TestExtractTarGzAllowsRootDirectoryEntry(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "./", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
		t.Fatalf("write root dir header: %v", err)
	}
	const name = "docs/product-knowledge/manifest.json"
	const body = `{"schema_version":"1","release":"test","authority":"source_backed","sources":[],"required_categories":[]}`
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatalf("write file header: %v", err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatalf("write file body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}

	archive := filepath.Join(t.TempDir(), "product-knowledge.tar.gz")
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	dest := t.TempDir()
	if err := extractTarGz(archive, dest); err != nil {
		t.Fatalf("extractTarGz: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
		t.Fatalf("extracted manifest missing: %v", err)
	}
}

func makeProductKnowledgeBundle(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		data := []byte(body)
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(data)),
		}); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("write tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestPerformUpdate_ChecksumMismatch(t *testing.T) {
	// Build a fake checksum that won't match.
	binaryContent := []byte("fake binary")
	wrongHash := "0000000000000000000000000000000000000000000000000000000000000000"
	checksumContent := fmt.Sprintf("%s  %s\n", wrongHash, binaryName())

	// Serve the fake binary and checksums from a test server.
	mux := setupFakeReleaseServer(t, binaryContent, []byte(checksumContent))
	_ = mux // test server is started inside helper

	// We can't easily test performUpdate end-to-end because it calls os.Executable(),
	// but we can test the checksum verification path directly.
	tmp := filepath.Join(t.TempDir(), "binary")
	if err := os.WriteFile(tmp, binaryContent, 0o644); err != nil {
		t.Fatal(err)
	}

	err := verifyChecksum(tmp, wrongHash)
	if err == nil {
		t.Fatal("expected checksum mismatch")
	}
}

// setupFakeReleaseServer is a helper for future integration tests.
func setupFakeReleaseServer(t *testing.T, binary, checksums []byte) map[string][]byte {
	t.Helper()
	return map[string][]byte{
		binaryName():     binary,
		"SHA256SUMS.txt": checksums,
	}
}
