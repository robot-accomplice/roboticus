package productknowledge

import (
	"path/filepath"
	"strings"
	"testing"
)

// A release-pinned source (the release-notes) must reference the SAME release the pack declares.
// The v1.6.0 pack shipped still pointing at v1.5.1 release notes -- exactly the rot the
// keep-current discipline exists to catch (KOP-92 (#325)). This fails loud on that drift.
func TestPack_ReleasePinnedSourcesAreCurrent(t *testing.T) {
	repoRoot := repoRootForTest(t)
	manifest, err := LoadManifest(filepath.Join(repoRoot, ManifestRelativePath))
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	release := strings.TrimSpace(manifest.Release)
	if release == "" {
		t.Fatal("manifest.release is empty")
	}
	for _, src := range manifest.Sources {
		// Release-notes sources live under docs/releases/ and are version-pinned by filename.
		if !strings.Contains(src.Path, "docs/releases/") {
			continue
		}
		if !strings.Contains(src.Path, release) {
			t.Errorf("release-pinned source %q path %q does not reference the pack release %q -- stale (update the manifest to the current release notes)",
				src.ID, src.Path, release)
		}
	}
}
