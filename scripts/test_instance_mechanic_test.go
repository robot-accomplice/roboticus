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
		`SUBCOMMANDS = ("health", "archive", "hydrate", "refresh", "fresh", "verify-provider")`,
		`def ensure_not_same_path(source: Path, target: Path)`,
		`def run_health(root: Path)`,
		`def create_archive(source: Path, archive_path: Path)`,
		`def hydrate_archive(archive_path: Path, target: Path)`,
		`def refresh_from_archive(archive_path: Path, target: Path)`,
		`def verify_provider(target: Path, provider: str, model: str, timeout: str, roboticus_bin: str, repo_root: Optional[Path])`,
		`def find_executable(name: str, fallbacks: Tuple[Path, ...]) -> Optional[Path]:`,
		`"verify-provider"`,
		`if not result.get("ok"):`,
		`"keystore"`,
		`"--config"`,
		`def connect_sqlite_readonly(path: Path, immutable: bool = False) -> sqlite3.Connection:`,
		`immutable=1`,
		`def remove_test_home(target: Path)`,
		`def make_tree_writable(target: Path)`,
		`shutil.rmtree(target, onerror=make_writable_and_retry)`,
		`stat.S_IWUSR`,
		`def create_fresh_home(target: Path)`,
		`source = connect_sqlite_readonly(source_db)`,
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
		`def normalize_provider_sidecar_paths(content: str, isolated_root: Path) -> str:`,
		`"machine-id"`,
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

func TestBehaviorSoakSupportsFailFastMode(t *testing.T) {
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
		`SOAK_FAIL_FAST                1=stop scheduling scenarios after the first`,
		`"--fail-fast"`,
		`os.environ["SOAK_FAIL_FAST"] = "1"`,
		`FAIL_FAST = os.environ.get("SOAK_FAIL_FAST", "0") == "1"`,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			t.Fatalf("behavior soak fail-fast contract missing marker %q", marker)
		}
	}
	if strings.Count(text, "if FAIL_FAST:") < 2 || strings.Count(text, "break") < 2 {
		t.Fatal("behavior soak fail-fast contract must stop multiple failure paths")
	}
}

func TestBehaviorSoakRejectsStatusOnlyWebEvidence(t *testing.T) {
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
		`"fresh_external_route_link_status_only"`,
		`is_structural_only_answer`,
		`fresh external info prompt finalized structural-only answer content`,
		`has_status_only_successful_web_read`,
		`fresh external info prompt treated URL/status-only web output as source evidence`,
		`no route-specific details`,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			t.Fatalf("behavior soak status-only web evidence contract missing marker %q", marker)
		}
	}
}

func TestAgencyAutonomyDrillUsesIsolatedRuntimeEvidence(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	path := filepath.Join(testDir, "run-agency-autonomy-drill.py")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(data)

	required := []string{
		`refusing to run agency/autonomy drill against production path`,
		`"agency.config.patch"`,
		`CONFIRM AGENCY AUTHORITY CHANGE`,
		`"agency.config.updated"`,
		`restart_required`,
		`loop_active`,
		`SELECT COUNT(*) AS count FROM agency_evaluations`,
		`FROM agency_decisions`,
		`websocket-events.jsonl`,
		`daemon.log`,
		`roboticus-v1.1.0-agency-autonomy-evidence.zip`,
		`production_paths_used`,
		`assert_config_patch_target`,
		`expected isolated target config`,
		`--seed-memory-candidate`,
		`--expect-candidate`,
		`--cloud-token-daily-limit`,
		`agency_disabled_for_controlled_start`,
		`wait_for_decision_outcomes`,
		`manage-roboticus-test-instance.py`,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			t.Fatalf("agency/autonomy drill contract missing marker %q", marker)
		}
	}
	if strings.Contains(text, `"/api/`) || strings.Contains(text, `'/api/`) {
		t.Fatal("agency/autonomy drill must not use same-origin REST API loopback")
	}
}
