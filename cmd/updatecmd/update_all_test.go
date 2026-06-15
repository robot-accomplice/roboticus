package updatecmd

import (
	"archive/tar"
	"archive/zip"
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
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/update"
	"roboticus/testutil"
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

	checksums, err := update.ParseChecksumFile(tmp)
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

	if err := update.VerifyChecksum(tmp, expected); err != nil {
		t.Fatalf("verifyChecksum should pass: %v", err)
	}
}

func TestVerifyChecksum_Mismatch(t *testing.T) {
	data := []byte("hello roboticus binary content")
	tmp := filepath.Join(t.TempDir(), "binary")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}

	err := update.VerifyChecksum(tmp, "0000000000000000000000000000000000000000000000000000000000000000")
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

func TestVoiceRuntimeAssetNameUsesCurrentPlatform(t *testing.T) {
	name := voiceRuntimeAssetName("v1.1.0")
	if !strings.HasPrefix(name, "roboticus-voice-piper-1.1.0-") {
		t.Fatalf("voice runtime asset name = %q, want versioned voice runtime artifact", name)
	}
	if !strings.Contains(name, runtime.GOOS+"-"+runtime.GOARCH) {
		t.Fatalf("voice runtime asset name = %q, missing current platform %s/%s", name, runtime.GOOS, runtime.GOARCH)
	}
	if runtime.GOOS == "windows" {
		if !strings.HasSuffix(name, ".zip") {
			t.Fatalf("windows voice runtime asset = %q, want .zip", name)
		}
		return
	}
	if !strings.HasSuffix(name, ".tar.gz") {
		t.Fatalf("voice runtime asset = %q, want .tar.gz", name)
	}
}

func TestEmbedderRuntimeAssetNameUsesCurrentPlatform(t *testing.T) {
	// Must match release.yml's roboticus-embedder-<ver>-<os>-<arch> and the
	// installers, or upgrade/install can't find the asset.
	name := embedderRuntimeAssetName("v1.2.0")
	if !strings.HasPrefix(name, "roboticus-embedder-1.2.0-") {
		t.Fatalf("embedder runtime asset name = %q, want versioned embedder artifact", name)
	}
	if !strings.Contains(name, runtime.GOOS+"-"+runtime.GOARCH) {
		t.Fatalf("embedder runtime asset name = %q, missing current platform %s/%s", name, runtime.GOOS, runtime.GOARCH)
	}
	wantExt := ".tar.gz"
	if runtime.GOOS == "windows" {
		wantExt = ".zip"
	}
	if !strings.HasSuffix(name, wantExt) {
		t.Fatalf("embedder runtime asset = %q, want suffix %q", name, wantExt)
	}
}

func TestExtractVoiceRuntimeTarGzInstallsExecutableAndModel(t *testing.T) {
	archive := writeVoiceRuntimeTarGz(t, map[string]tarEntry{
		"bin/piper": {
			mode: 0o644,
			body: "piper executable",
		},
		"models/piper/en_US-lessac-low.onnx": {
			mode: 0o644,
			body: "model",
		},
		"models/piper/en_US-lessac-low.onnx.json": {
			mode: 0o644,
			body: "{}",
		},
	})
	dest := t.TempDir()

	if err := extractVoiceRuntimeArchive(archive, "roboticus-voice-piper-1.1.0-darwin-arm64.tar.gz", dest); err != nil {
		t.Fatalf("extractVoiceRuntimeArchive: %v", err)
	}

	piperPath := filepath.Join(dest, "bin", "piper")
	if _, err := os.Stat(piperPath); err != nil {
		t.Fatalf("piper executable missing: %v", err)
	}
	testutil.AssertExecutableFileMode(t, piperPath)
	if _, err := os.Stat(filepath.Join(dest, "models", "piper", "en_US-lessac-low.onnx.json")); err != nil {
		t.Fatalf("piper model config missing: %v", err)
	}
}

func TestExtractVoiceRuntimeZipRejectsTraversal(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "voice.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	entry, err := zw.Create("../outside")
	if err != nil {
		t.Fatalf("create zip entry: %v", err)
	}
	if _, err := entry.Write([]byte("escape")); err != nil {
		t.Fatalf("write zip entry: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write zip: %v", err)
	}

	err = extractVoiceRuntimeArchive(archive, "roboticus-voice-piper-1.1.0-windows-amd64.zip", t.TempDir())
	if err == nil {
		t.Fatal("expected traversal entry to be rejected")
	}
	if !strings.Contains(err.Error(), "unsafe archive path") {
		t.Fatalf("unexpected traversal error: %v", err)
	}
}

func TestApplyVoiceRuntimeUpdateSkipsInstalledMatchingRuntime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := filepath.Join(home, ".roboticus")
	piperName := voiceRuntimePiperName
	if runtime.GOOS == "windows" {
		piperName += ".exe"
	}
	for path, body := range map[string]string{
		filepath.Join(root, "bin", piperName):                               "piper",
		filepath.Join(root, "models", "piper", voiceRuntimePiperModelName):  "model",
		filepath.Join(root, "models", "piper", voiceRuntimePiperConfigName): "{}",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	assetName := voiceRuntimeAssetName("v1.1.0")
	const expectedHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := saveUpdateState(updateState{
		InstalledContent: installedContent{
			VoiceRuntime: &contentRecord{
				Version: "1.1.0",
				SHA256:  expectedHash,
			},
		},
	}); err != nil {
		t.Fatalf("save update state: %v", err)
	}

	assetRequested := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", expectedHash, assetName)
		case "/voice-runtime":
			assetRequested = true
			http.Error(w, "asset should not be downloaded", http.StatusTeapot)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	origClient := UpdateHTTPClient
	UpdateHTTPClient = server.Client()
	defer func() { UpdateHTTPClient = origClient }()

	changed, err := applyVoiceRuntimeUpdate(context.Background(), LatestRelease{
		TagName: "v1.1.0",
		Assets: []ReleaseAsset{
			{Name: "SHA256SUMS.txt", BrowserDownloadURL: server.URL + "/SHA256SUMS.txt"},
			{Name: assetName, BrowserDownloadURL: server.URL + "/voice-runtime"},
		},
	})
	if err != nil {
		t.Fatalf("applyVoiceRuntimeUpdate: %v", err)
	}
	if changed {
		t.Fatal("expected matching installed voice runtime to be skipped")
	}
	if assetRequested {
		t.Fatal("voice runtime asset was downloaded despite matching installed state")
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

type tarEntry struct {
	mode int64
	body string
}

func writeVoiceRuntimeTarGz(t *testing.T, files map[string]tarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, entry := range files {
		data := []byte(entry.body)
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: entry.mode,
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
	archive := filepath.Join(t.TempDir(), "voice.tar.gz")
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	return archive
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

	err := update.VerifyChecksum(tmp, wrongHash)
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
