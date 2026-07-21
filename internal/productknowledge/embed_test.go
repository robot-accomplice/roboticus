package productknowledge

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRootForTest walks up from the test's working dir to the module root (the dir with go.mod).
func repoRootForTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found walking up from test dir")
		}
		dir = parent
	}
}

// A fresh, air-gapped install has NO fetched pack under ~/.roboticus/product-knowledge. The
// service must still resolve product knowledge from the embedded pack, or the agent is blind to
// its own config/function offline (#325 offline-first).
func TestService_ResolvesFromEmbeddedWhenNoFilesystemPack(t *testing.T) {
	emptyRoot := t.TempDir() // deliberately contains no docs/product-knowledge
	svc, err := NewServiceFromCandidates([]string{emptyRoot})
	if err != nil {
		t.Fatalf("must fall back to the embedded pack when no filesystem pack exists: %v", err)
	}
	if svc.Root() != "embedded" {
		t.Fatalf("expected embedded origin, got %q", svc.Root())
	}
	summary := svc.SourceSummaryFor("how do I configure the models primary and providers", 5)
	if strings.TrimSpace(summary) == "" {
		t.Fatal("embedded pack returned no sources for a config question")
	}
	if !strings.Contains(strings.ToLower(summary), "config") {
		t.Errorf("embedded config answer should surface a configuration source; got: %q", summary)
	}
}

// The embedded mirror is a generated artifact (scripts/gen-embedded-pack.sh). This is the
// ANTI-ROT drift gate: it compares the embedded copies byte-for-byte against the CURRENT repo
// manifest + every source it declares, and asserts the mirror carries nothing stale/extra. Any
// change to the repo manifest or a referenced doc that isn't re-mirrored FAILS here -- so the
// offline pack cannot silently drift from the source of truth. (#325 keep-current discipline.)
func TestEmbeddedPackMatchesManifest(t *testing.T) {
	repoRoot := repoRootForTest(t)
	fsys := EmbeddedPackFS()

	// 1) embedded manifest == repo manifest, byte-for-byte.
	repoManifest, err := os.ReadFile(filepath.Join(repoRoot, ManifestRelativePath))
	if err != nil {
		t.Fatalf("read repo manifest: %v", err)
	}
	embManifest, err := fs.ReadFile(fsys, ManifestRelativePath)
	if err != nil {
		t.Fatalf("read embedded manifest: %v", err)
	}
	if !bytes.Equal(repoManifest, embManifest) {
		t.Fatalf("embedded manifest is STALE vs %s -- run scripts/gen-embedded-pack.sh", ManifestRelativePath)
	}

	// 2) every source declared by the CURRENT repo manifest is embedded byte-identical.
	manifest, err := LoadManifestFS(fsys)
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	declared := map[string]bool{ManifestRelativePath: true}
	for _, src := range manifest.Sources {
		declared[src.Path] = true
		repoDoc, rerr := os.ReadFile(filepath.Join(repoRoot, src.Path))
		if rerr != nil {
			t.Errorf("repo source %q (%s) unreadable: %v", src.ID, src.Path, rerr)
			continue
		}
		embDoc, eerr := fs.ReadFile(fsys, src.Path)
		if eerr != nil {
			t.Errorf("embedded pack missing source %q (%s) -- run scripts/gen-embedded-pack.sh: %v", src.ID, src.Path, eerr)
			continue
		}
		if !bytes.Equal(repoDoc, embDoc) {
			t.Errorf("embedded source %q (%s) is STALE vs repo -- run scripts/gen-embedded-pack.sh", src.ID, src.Path)
		}
	}

	// 3) no stale/extra files in the mirror beyond the manifest + declared sources.
	err = fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !declared[path] {
			t.Errorf("embedded pack has an undeclared file %q -- stale mirror; run scripts/gen-embedded-pack.sh", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded pack: %v", err)
	}
}
