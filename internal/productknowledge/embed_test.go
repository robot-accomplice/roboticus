package productknowledge

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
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
// its own config/function offline (KOP-92 (#325) offline-first).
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

// A FETCHED pack that exists on disk but fails to load (corrupt/truncated -- here a manifest
// present but a referenced source doc missing) must NOT be masked as success behind the embedded
// floor: the error is surfaced (logged) AND the agent still falls back to embedded so it is not
// left blind (KOP-92 (#325) no-silent-failures; swarm tick-1 finding ISSUE-A).
func TestService_SurfacesCorruptFetchedPack_ThenFallsBackToEmbedded(t *testing.T) {
	root := t.TempDir()
	// A manifest that references a source doc we do NOT create -> BuildIndexFS fails on read.
	pkDir := filepath.Join(root, "docs", "product-knowledge")
	if err := os.MkdirAll(pkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema_version":"0.1.0","authority":"source_backed",` +
		`"rules":["do_not_store_derivable_content","cli_inventory_derives_from_help"],` +
		`"sources":[{"id":"x","path":"docs/MISSING.md","audience":"operator","surfaces":["cli"],"categories":["overview"]}],` +
		`"derivations":[{"id":"cli-root-help","kind":"cli_help","command":["roboticus","--help"],"categories":["cli"]}],` +
		`"required_categories":["overview","cli"]}`
	if err := os.WriteFile(filepath.Join(pkDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = prev }()

	svc, err := NewServiceFromCandidates([]string{root})
	if err != nil {
		t.Fatalf("must still fall back to embedded (agent not left blind): %v", err)
	}
	if svc.Root() != "embedded" {
		t.Fatalf("corrupt fetched pack must fall back to embedded, got root %q", svc.Root())
	}
	if !strings.Contains(buf.String(), "failed to load") {
		t.Errorf("corrupt fetched pack must be SURFACED (logged), not silently swallowed; log was: %q", buf.String())
	}
}

// A leftover on-disk pack from an older release (for example v1.4.0 in ~/.roboticus/product-knowledge)
// must NOT silently shadow a newer embedded pack compiled into the upgraded binary.
func TestService_PrefersNewerEmbeddedPackOverStaleDiskPack(t *testing.T) {
	root := t.TempDir()
	pkDir := filepath.Join(root, "docs", "product-knowledge")
	if err := os.MkdirAll(pkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs", "wiki"), 0o755); err != nil {
		t.Fatal(err)
	}
	staleManifest := `{"schema_version":"0.1.0","pack_version":"1.4.0.0","release":"v1.4.0","authority":"source_backed",` +
		`"rules":["do_not_store_derivable_content","cli_inventory_derives_from_help"],` +
		`"sources":[{"id":"wiki-home","path":"docs/wiki/Home.md","audience":"operator","surfaces":["wiki"],"categories":["overview"]}],` +
		`"derivations":[{"id":"cli-root-help","kind":"cli_help","command":["roboticus","--help"],"categories":["cli"]}],` +
		`"required_categories":["overview","cli"]}`
	if err := os.WriteFile(filepath.Join(pkDir, "manifest.json"), []byte(staleManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "wiki", "Home.md"), []byte("# Stale Home\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = prev }()

	svc, err := NewServiceFromCandidates([]string{root})
	if err != nil {
		t.Fatalf("NewServiceFromCandidates: %v", err)
	}
	if svc.Root() != "embedded" {
		t.Fatalf("expected newer embedded pack to win over stale v1.4.0 disk pack, got root %q", svc.Root())
	}
	if !strings.Contains(buf.String(), "older than the embedded pack") {
		t.Errorf("stale disk pack override must be logged; log was: %q", buf.String())
	}
}

// The embedded mirror is a generated artifact (scripts/gen-embedded-pack.sh). This is the
// ANTI-ROT drift gate: it compares the embedded copies byte-for-byte against the CURRENT repo
// manifest + every source it declares, and asserts the mirror carries nothing stale/extra. Any
// change to the repo manifest or a referenced doc that isn't re-mirrored FAILS here -- so the
// offline pack cannot silently drift from the source of truth. (KOP-92 (#325) keep-current discipline.)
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
