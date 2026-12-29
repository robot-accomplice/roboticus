package archfitness

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// legacyRenameTokenRe matches legacy ROBOTICUS_* environment variable names and
// the retired roboticus.toml filename (KOP-8). After the v1.7.0 rename to KOPOS_*
// and kopos.toml, any new occurrence in Go source or install scripts means code
// was written against the retired convention and would silently split the
// configuration surface.
var legacyRenameTokenRe = regexp.MustCompile(`\bROBOTICUS_[A-Z0-9_]+\b|\broboticus\.toml\b`)

func findLegacyRenameTokens(src string) []string {
	return legacyRenameTokenRe.FindAllString(src, -1)
}

func TestRenameRatchet_DetectsLegacyTokens(t *testing.T) {
	if got := findLegacyRenameTokens(`os.Getenv("ROBOTICUS_CHAT_SIDECAR_PORT")`); len(got) != 1 || got[0] != "ROBOTICUS_CHAT_SIDECAR_PORT" {
		t.Fatalf("expected ratchet to catch legacy env var, got %v", got)
	}
	if got := findLegacyRenameTokens(`filepath.Join(dir, "roboticus.toml")`); len(got) != 1 || got[0] != "roboticus.toml" {
		t.Fatalf("expected ratchet to catch legacy config filename, got %v", got)
	}
	if got := findLegacyRenameTokens(`os.Getenv("KOPOS_CONFIG_DIR") // kopos.toml`); len(got) != 0 {
		t.Fatalf("expected canonical kopos tokens to pass, got %v", got)
	}
}

func TestRenameRatchet_NoLegacyEnvVarsOrConfigFilenameInSource(t *testing.T) {
	root := repoRoot()

	var violations []string
	checkFile := func(absPath string) {
		raw, err := os.ReadFile(absPath)
		if err != nil {
			t.Fatalf("read %s: %v", absPath, err)
		}
		if hits := findLegacyRenameTokens(string(raw)); len(hits) > 0 {
			rel, _ := filepath.Rel(root, absPath)
			violations = append(violations, rel+": "+strings.Join(hits, ", "))
		}
	}

	for _, dir := range []string{"cmd", "internal"} {
		base := filepath.Join(root, dir)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// Embedded release notes document the historical v1.7.0 rename.
				if filepath.Base(path) == "embedded" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			checkFile(path)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}

	for _, script := range []string{"install.sh", "install.ps1"} {
		abs := filepath.Join(root, script)
		if _, err := os.Stat(abs); err == nil {
			checkFile(abs)
		}
	}

	if len(violations) > 0 {
		t.Fatalf("legacy ROBOTICUS_* / roboticus.toml tokens found in source (KOP-8 ratchet):\n  %s",
			strings.Join(violations, "\n  "))
	}
}
