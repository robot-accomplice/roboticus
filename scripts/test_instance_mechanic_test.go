package scripts_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTestInstanceMechanic_PinsArchiveHydrateContract(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	path := filepath.Join(testDir, "manage-roboticus-test-instance.py")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(data)

	required := []string{
		`SUBCOMMANDS = ("health", "archive", "hydrate", "refresh", "fresh")`,
		`def ensure_not_same_path(source: Path, target: Path)`,
		`def run_health(root: Path)`,
		`def create_archive(source: Path, archive_path: Path)`,
		`def hydrate_archive(archive_path: Path, target: Path)`,
		`def refresh_from_archive(archive_path: Path, target: Path)`,
		`def remove_test_home(target: Path)`,
		`def make_tree_writable(target: Path)`,
		`stat.S_IWUSR`,
		`def create_fresh_home(target: Path)`,
		`sqlite3.connect(f"file:{source_db}?mode=ro", uri=True)`,
		`source.backup(target)`,
		`PRAGMA quick_check`,
		`rewrite_toml_paths(`,
		`production root is read-only`,
		`archive_manifest.json`,
		`omitted_artifacts`,
		`target.exists()`,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			t.Fatalf("test-instance mechanic missing invariant marker %q", marker)
		}
	}
}

func TestBehaviorSoakCloneModeRequiresHydratedSource(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	path := filepath.Join(testDir, "run-agent-behavior-soak.py")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(data)

	required := []string{
		`SOAK_SOURCE_ROOT              Hydrated non-production roboticus home`,
		`state.db is copied from this hydrated source`,
		`scripts/manage-roboticus-test-instance.py archive`,
		`scripts/manage-roboticus-test-instance.py hydrate`,
		`source database required for clone mode`,
		`copy_sqlite_snapshot(source_db_path, db_path)`,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			t.Fatalf("behavior soak clone contract missing marker %q", marker)
		}
	}
	if strings.Contains(text, "state.db is never copied from this root") {
		t.Fatal("behavior soak still documents config-only clone semantics")
	}
}
