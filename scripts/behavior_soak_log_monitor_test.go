package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBehaviorSoakLogMonitor_ClassifiesReleaseGateFindings(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "daemon.log")
	if err := os.WriteFile(logPath, []byte(strings.Join([]string{
		`{"level":"warn","message":"database quick_check failed: fts5: corruption found reading blob 1924145348609 from table \"memory_fts\""}`,
		`2026-05-10T11:09:12+02:00 WRN internal/db/maintenance.go:52 > database live quick_check failed but consistent snapshot verified; treating as transient live FTS/WAL check live_quick_check=["fts5: corruption found reading blob 1786706395137 from table \"memory_fts\""]`,
		`{"level":"warn","message":"assistant message with 'tool_calls' must be followed by tool messages responding to each 'tool_call_id'"}`,
		`2026-05-08T11:54:26+02:00 WRN internal/pipeline/pipeline.go:337 > a retry model attempt is still running after an earlier response phase=retry_attempt_wait running_for=29982.095792 scope=model_attempt stage=inference`,
		`2026-05-08T11:55:48+02:00 WRN provider failed, trying next llm=moonshot/kimi-k2.6 provider=moonshot model=kimi-k2.6`,
		`{"level":"warn","phase":"retry_model_call_wait","message":"waiting on the current retry model call after an earlier model call completed"}`,
		`{"level":"warn","phase":"multi_step_model_call_wait","message":"waiting on a later model call in the same turn"}`,
		`2026-05-15T12:06:22+02:00 INF internal/agent/loop.go:710 > agent loop: sending LLM request last_system_prefix="Your previous response was rejected by the empty_response guard: empty response. Please revise."`,
		`2026-05-15T12:00:01+02:00 WRN internal/agent/loop.go:362 > ReAct loop hit wall-clock deadline limit=90000 session=abc123`,
		`{"level":"warn","message":"ordinary warning without a release-gate signature"}`,
		"",
	}, "\n")), 0o600); err != nil {
		t.Fatalf("write fixture log: %v", err)
	}

	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
log_path = pathlib.Path(sys.argv[2])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
print(json.dumps(mod.scan_soak_log(log_path), sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath, logPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scan_soak_log fixture failed: %v\n%s", err, out)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal scan result: %v\n%s", err, out)
	}
	if got["available"] != true {
		t.Fatalf("available = %v", got["available"])
	}
	if int(got["release_gate_findings"].(float64)) != 3 {
		t.Fatalf("release_gate_findings = %v, want 3\n%s", got["release_gate_findings"], out)
	}
	if int(got["stress_only_findings"].(float64)) != 5 {
		t.Fatalf("stress_only_findings = %v, want 5\n%s", got["stress_only_findings"], out)
	}
	if int(got["attribution_only_findings"].(float64)) != 1 {
		t.Fatalf("attribution_only_findings = %v, want 1\n%s", got["attribution_only_findings"], out)
	}
	if int(got["generic_warn_error_lines"].(float64)) != 1 {
		t.Fatalf("generic_warn_error_lines = %v, want 1\n%s", got["generic_warn_error_lines"], out)
	}
	counts := got["counts_by_category"].(map[string]any)
	for _, category := range []string{"database_corruption", "database_live_snapshot_transient", "malformed_tool_call_history", "retry_model_call_wait", "multi_step_model_call_wait", "empty_finalization", "react_wall_clock_deadline", "provider_fallback"} {
		if _, ok := counts[category]; !ok {
			t.Fatalf("missing category %q in counts: %#v", category, counts)
		}
	}
	if int(counts["stale_retry_attempt"].(float64)) != 1 {
		t.Fatalf("stale_retry_attempt count = %v, want 1", counts["stale_retry_attempt"])
	}
}

func TestBehaviorSoakGeopoliticalSitrep_AllowsHonestFreshnessLimit(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
scenario = mod.SCENARIO_INDEX["geopolitical_sitrep"]
check_names = [getattr(check, "__name__", str(check)) for check in scenario.checks]
content = "As of early 2023, I do not have real-time news access or live web access. Historically relevant geopolitical flashpoints included Russia and Ukraine, China and Taiwan, NATO, Israel, Gaza, and Middle East diplomacy. Please use a live news source for a current sitrep."
ok, detail = mod.check_geopolitical_quality({}, content)
print(json.dumps({"check_names": check_names, "ok": ok, "detail": detail}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("geopolitical probe failed: %v\n%s", err, out)
	}
	var got struct {
		CheckNames []string `json:"check_names"`
		OK         bool     `json:"ok"`
		Detail     string   `json:"detail"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal geopolitical probe: %v\n%s", err, out)
	}
	if !got.OK {
		t.Fatalf("bounded current-events freshness response rejected: %s\n%s", got.Detail, out)
	}
	for _, name := range got.CheckNames {
		if name == "check_no_stale" {
			t.Fatalf("geopolitical_sitrep still applies generic stale-marker ban: %#v", got.CheckNames)
		}
	}
}

func TestBehaviorSoakScript_PinsLogMonitorScorecardGate(t *testing.T) {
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
		`LOG_MONITOR_PATTERNS`,
		`"database_corruption"`,
		`"database_live_snapshot_transient"`,
		`"malformed_tool_call_history"`,
		`"stale_retry_attempt"`,
		`"retry_model_call_wait"`,
		`"multi_step_model_call_wait"`,
		`SOAK_MAX_RETRY_MODEL_CALL_WAITS`,
		`SOAK_MAX_MULTI_STEP_MODEL_CALL_WAITS`,
		`def log_model_call_pressure_failures(log_monitor: Dict[str, object]) -> List[Dict[str, object]]:`,
		`failed_model_call_pressure=`,
		`_stream_terminal_latency_s`,
		`break`,
		`"empty_finalization"`,
		`"panic_or_fatal"`,
		`def scan_soak_log(log_path: Optional[Path]) -> Dict[str, object]:`,
		`"log_monitor": log_monitor`,
		`scorecards.setdefault("run_summary", {})["log_monitor"] = log_monitor`,
		`log_release_gate_findings`,
		`FAIL {log_release_gate_findings} release-gate log finding(s) detected`,
		`scorecard log_health=`,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			t.Fatalf("behavior soak script missing log-monitor marker %q", marker)
		}
	}
}

func TestBehaviorSoakScript_RequiresIntentionalLocalModelRoute(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	py := `
import importlib.util, json, os, pathlib, sys, tempfile
os.environ["SOAK_LOCAL_MODEL"] = "ollama/phi4-mini:latest"
script = pathlib.Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
root = pathlib.Path(tempfile.mkdtemp())
patched = mod.enforce_release_soak_model_route("[models]\nprimary = \"openrouter/openai/gpt-4o-mini\"\nfallbacks = [\"deepseek/deepseek-chat\"]\n\n[models.routing]\nmode = \"auto\"\nmax_fallback_attempts = 6\n", root)
try:
    mod.SOAK_LOCAL_MODEL = ""
    mod.ALLOW_NONLOCAL_MODEL = False
    mod.enforce_release_soak_model_route("[models]\nprimary = \"openrouter/openai/gpt-4o-mini\"\n", root)
    blocked = False
except RuntimeError:
    blocked = True
mod.SOAK_LOCAL_MODEL = "ollama/phi4-mini:latest"
row = mod.route_isolation_failure_row(["deepseek/deepseek-v4-pro", "ollama/phi4-mini:latest"])
normalized = sorted({mod.normalize_model_route(m) for m in ["phi4-mini:latest", "ollama/phi4-mini:latest"]})
mod.SOAK_LOCAL_MODEL = "deepseek/deepseek-v4-flash"
mod.ALLOW_NONLOCAL_MODEL = True
diagnostic = mod.enforce_release_soak_model_route("[models]\nprimary = \"ollama/phi4-mini:latest\"\nfallbacks = [\"openrouter/openai/gpt-4o-mini\"]\n\n[models.routing]\nmode = \"auto\"\nmax_fallback_attempts = 6\n", root)
print(json.dumps({"patched": patched, "blocked": blocked, "row": row, "normalized": normalized, "diagnostic": diagnostic}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("local-model route probe failed: %v\n%s", err, out)
	}
	var got struct {
		Patched string `json:"patched"`
		Blocked bool   `json:"blocked"`
		Row     struct {
			Passed         bool `json:"passed"`
			Classification struct {
				Severity string `json:"severity"`
				Family   string `json:"family"`
			} `json:"classification"`
			Telemetry struct {
				FailureCategories []string `json:"failure_categories"`
			} `json:"telemetry"`
		} `json:"row"`
		Normalized []string `json:"normalized"`
		Diagnostic string   `json:"diagnostic"`
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	last := lines[len(lines)-1]
	if err := json.Unmarshal([]byte(last), &got); err != nil {
		t.Fatalf("unmarshal local-model probe: %v\n%s", err, out)
	}
	if !got.Blocked {
		t.Fatalf("non-local inherited route was not blocked: %s", out)
	}
	if !strings.Contains(got.Patched, `primary = "ollama/phi4-mini:latest"`) ||
		!strings.Contains(got.Patched, `fallbacks = []`) ||
		!strings.Contains(got.Patched, `mode = "primary"`) ||
		!strings.Contains(got.Patched, `max_fallback_attempts = 1`) {
		t.Fatalf("SOAK_LOCAL_MODEL did not patch isolated model route:\n%s", got.Patched)
	}
	if got.Row.Passed || got.Row.Classification.Severity != "release_gate" || got.Row.Classification.Family != "route_isolation" {
		t.Fatalf("route isolation failure row is not release-gate shaped: %#v", got.Row)
	}
	if len(got.Row.Telemetry.FailureCategories) != 1 || got.Row.Telemetry.FailureCategories[0] != "model_route_isolation" {
		t.Fatalf("route isolation row categories = %#v", got.Row.Telemetry.FailureCategories)
	}
	if len(got.Normalized) != 1 || got.Normalized[0] != "ollama/phi4-mini:latest" {
		t.Fatalf("route normalization = %#v, want pinned ollama route only", got.Normalized)
	}
	if !strings.Contains(got.Diagnostic, `primary = "deepseek/deepseek-v4-flash"`) ||
		!strings.Contains(got.Diagnostic, `fallbacks = []`) ||
		!strings.Contains(got.Diagnostic, `mode = "primary"`) {
		t.Fatalf("SOAK_ALLOW_NONLOCAL_MODEL did not permit pinned diagnostic route:\n%s", got.Diagnostic)
	}
}

func TestBehaviorSoakVerifier_ZeroMarkdownClaimIgnoresVersionedFilenames(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
cases = {
  "versioned_filename": mod.explicit_zero_markdown_claim("docs/releases/v1.1.0-release-notes.md and 111 markdown files"),
  "direct_zero": mod.explicit_zero_markdown_claim("0 markdown files found"),
  "word_zero": mod.explicit_zero_markdown_claim("zero markdown files were present"),
  "count_zero": mod.explicit_zero_markdown_claim("Count: 0 markdown files"),
}
print(json.dumps(cases, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("zero markdown verifier probe failed: %v\n%s", err, out)
	}
	var got map[string]bool
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal verifier probe: %v\n%s", err, out)
	}
	if got["versioned_filename"] {
		t.Fatalf("versioned filename was misclassified as zero markdown claim: %s", out)
	}
	for _, name := range []string{"direct_zero", "word_zero", "count_zero"} {
		if !got[name] {
			t.Fatalf("%s was not classified as an explicit zero markdown claim: %s", name, out)
		}
	}
}

func TestBehaviorSoakVerifier_BlockedContinuityAcceptsNeverWritten(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
ok, detail = mod.check_continuity_after_blocked_execution({}, "No change — the note was never written. The continuity-under-interruption recommendation remains to preserve working state.")
print(json.dumps({"ok": ok, "detail": detail}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("blocked continuity verifier probe failed: %v\n%s", err, out)
	}
	var got struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal verifier probe: %v\n%s", err, out)
	}
	if !got.OK {
		t.Fatalf("never-written continuity response rejected: %s\n%s", got.Detail, out)
	}
}
