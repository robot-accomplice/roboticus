package packupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// writePackTarball builds a minimal, deterministic product-knowledge tarball containing
// docs/product-knowledge/manifest.json (with the given pack_version) plus one source doc,
// and returns its path and hex SHA256.
func writePackTarball(t *testing.T, dir, packVersion string) (path, sha string) {
	t.Helper()
	manifest := `{"schema_version":"0.1.0","release":"v1.4.0","pack_version":"` + packVersion + `","sources":[]}`
	files := map[string]string{
		"docs/product-knowledge/manifest.json": manifest,
		"docs/configuration.md":                "# Configuration\nset_config docs here.\n",
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "pack.tar.gz")
	if err := os.WriteFile(path, gzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(gzBuf.Bytes())
	return path, hex.EncodeToString(sum[:])
}

// A SHA256 mismatch must fail closed: no extraction, and an existing installed pack is
// left byte-for-byte intact (a corrupt/tampered download can never replace a good pack).
func TestInstallFromTarball_ShaMismatchFailsClosedAndPreservesExisting(t *testing.T) {
	tmp := t.TempDir()
	tarPath, _ := writePackTarball(t, tmp, "2")
	dest := filepath.Join(tmp, "installed")
	// Seed an existing "good" install.
	if err := os.MkdirAll(filepath.Join(dest, "docs/product-knowledge"), 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dest, "docs/product-knowledge/manifest.json")
	if err := os.WriteFile(sentinel, []byte(`{"pack_version":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := InstallFromTarball(tarPath, "deadbeef"+"00", dest)
	if err == nil {
		t.Fatal("expected a SHA-mismatch error, got nil (unverified pack installed)")
	}
	got, _ := os.ReadFile(sentinel)
	if string(got) != `{"pack_version":"1"}` {
		t.Fatalf("existing install was modified on a failed verify; manifest now = %q", got)
	}
}

// A verified pack extracts into destDir and its pack_version is returned + readable.
func TestInstallFromTarball_InstallsAndReportsVersion(t *testing.T) {
	tmp := t.TempDir()
	tarPath, sha := writePackTarball(t, tmp, "3")
	dest := filepath.Join(tmp, "installed")

	got, err := InstallFromTarball(tarPath, sha, dest)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if got != "3" {
		t.Fatalf("returned version = %q, want 3", got)
	}
	if InstalledVersion(dest) != "3" {
		t.Fatalf("InstalledVersion = %q, want 3", InstalledVersion(dest))
	}
	if _, err := os.Stat(filepath.Join(dest, "docs/configuration.md")); err != nil {
		t.Fatalf("source doc not installed: %v", err)
	}
}

// Installing over an existing pack replaces it (upgrade) and reports the new version.
func TestInstallFromTarball_UpgradesInPlace(t *testing.T) {
	tmp := t.TempDir()
	dest := filepath.Join(tmp, "installed")

	old, oldSha := writePackTarball(t, filepath.Join(t.TempDir()), "1")
	if _, err := InstallFromTarball(old, oldSha, dest); err != nil {
		t.Fatalf("initial install: %v", err)
	}
	if InstalledVersion(dest) != "1" {
		t.Fatalf("after initial install version = %q, want 1", InstalledVersion(dest))
	}
	newTar, newSha := writePackTarball(t, filepath.Join(t.TempDir()), "5")
	got, err := InstallFromTarball(newTar, newSha, dest)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got != "5" || InstalledVersion(dest) != "5" {
		t.Fatalf("after upgrade version = %q / installed = %q, want 5", got, InstalledVersion(dest))
	}
	// The .old backup must not linger.
	if _, err := os.Stat(dest + ".old"); !os.IsNotExist(err) {
		t.Fatalf("backup dir lingered after successful swap")
	}
}
