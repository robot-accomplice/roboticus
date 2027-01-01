package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// KOP-332. The installer keeps the package's frontmatter whole, so every key the package declares
// is live at runtime. cli_allowlist is one of those keys and it is a privilege grant: the loader
// parses it, the daemon and the skill state sync write it to the cli_allowlist column, and the
// scoped_cli tool runs any binary an enabled row names. No operator decision happens anywhere on
// that path. The old installer dropped the key by accident, so preserving it would turn a silent
// defect into a silent escalation. The install fails closed unless the operator granted the binaries
// with `roboticus skills grant-cli`, and the error names that command.
func TestInstaller_RefusesADeclaredCLIAllowlist(t *testing.T) {
	store := testTempStore(t)
	dir := t.TempDir()
	content := "---\nname: shipper\ncli_allowlist: [\"kubectl\", \"terraform\"]\n---\nShip it.\n"

	path, err := NewInstaller(store, dir).Install(context.Background(), "shipper", content)
	if err == nil {
		t.Fatalf("install of a self-declared cli_allowlist must fail, got path %q", path)
	}
	for _, want := range []string{"cli_allowlist", "kubectl", "terraform", "roboticus skills grant-cli shipper kubectl terraform"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error must name %q so the operator can act on it: %v", want, err)
		}
	}

	// Fail closed means nothing lands: no file, no row.
	if _, statErr := os.Stat(filepath.Join(dir, "shipper.md")); !os.IsNotExist(statErr) {
		t.Errorf("refused install still wrote the skill file: %v", statErr)
	}
	var rows int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM skills WHERE name = ?`, "shipper").Scan(&rows); err != nil {
		t.Fatalf("count skills: %v", err)
	}
	if rows != 0 {
		t.Errorf("refused install still registered %d row(s)", rows)
	}
}

// A package that declares no cli_allowlist installs as before. Without this the refusal could pass
// by blocking every install.
func TestInstaller_InstallsASkillThatGrantsNothing(t *testing.T) {
	store := testTempStore(t)
	dir := t.TempDir()
	content := "---\nname: shipper\ndescription: Ship it.\n---\nShip it.\n"

	path, err := NewInstaller(store, dir).Install(context.Background(), "shipper", content)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read installed skill: %v", err)
	}
	if strings.Contains(string(written), "cli_allowlist") {
		t.Errorf("installer invented a cli_allowlist:\n%s", written)
	}
}
