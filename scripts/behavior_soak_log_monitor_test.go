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
		`{"level":"warn","message":"assistant message with 'tool_calls' must be followed by tool messages responding to each 'tool_call_id'"}`,
		`2026-05-08T11:55:48+02:00 WRN provider failed, trying next llm=moonshot/kimi-k2.6 provider=moonshot model=kimi-k2.6`,
		`{"level":"warn","phase":"retry_attempt_wait","message":"waiting on the current retry model attempt after an earlier model attempt completed"}`,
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
	if int(got["attribution_only_findings"].(float64)) != 1 {
		t.Fatalf("attribution_only_findings = %v, want 1\n%s", got["attribution_only_findings"], out)
	}
	if int(got["generic_warn_error_lines"].(float64)) != 1 {
		t.Fatalf("generic_warn_error_lines = %v, want 1\n%s", got["generic_warn_error_lines"], out)
	}
	counts := got["counts_by_category"].(map[string]any)
	for _, category := range []string{"database_corruption", "malformed_tool_call_history", "stale_retry_attempt", "provider_fallback"} {
		if _, ok := counts[category]; !ok {
			t.Fatalf("missing category %q in counts: %#v", category, counts)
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
		`"malformed_tool_call_history"`,
		`"stale_retry_attempt"`,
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
