package plugin

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadManifestDir_AcceptsPluginToml proves the loader accepts plugin.toml as a
// manifest alias (real hand-placed plugins like claude-code use it; its schema is
// identical to manifest.toml). manifest.toml is still accepted.
func TestLoadManifestDir_AcceptsPluginToml(t *testing.T) {
	for _, fname := range []string{"plugin.toml", "manifest.toml"} {
		dir := t.TempDir()
		body := "name = \"p\"\nversion = \"1.0.0\"\ndescription = \"d\"\n"
		if err := os.WriteFile(filepath.Join(dir, fname), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		m, err := LoadManifestDir(dir)
		if err != nil {
			t.Fatalf("%s should be accepted: %v", fname, err)
		}
		if err := ValidateManifest(m); err != nil {
			t.Fatalf("%s manifest invalid: %v", fname, err)
		}
		if m.Name != "p" {
			t.Fatalf("%s: name not parsed", fname)
		}
	}
}
