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
		`{"level":"warn","message":"provider rejected request: orphaned tool_calls detected in conversation history"}`,
		// Healthy reflection whose PROSE says "orphaned tasks" on a line that also
		// carries the zerolog tool_calls=0 field — must NOT be flagged (the old
		// unbounded `orphaned .*tool_calls?` spanned prose-to-field and misfired).
		`2026-06-10T16:07:01+04:00 INF internal/agent/loop.go:1481 > agent loop: reflection response received content_len=743 content_preview="Based on the observable runtime state — three untracked Go projects languishing without version control, dozens of orphaned tasks (swaps, tax payouts, audits, bounties) stuck in pending" finish_reason=stop llm=deepseek/deepseek-v4-flash tool_calls=0 turn=2`,
		`2026-05-08T11:54:26+02:00 WRN internal/pipeline/pipeline.go:337 > a retry model attempt is still running after an earlier response phase=retry_attempt_wait running_for=29982.095792 scope=model_attempt stage=inference`,
		`2026-05-08T11:55:48+02:00 WRN provider failed, trying next llm=moonshot/kimi-k2.6 provider=moonshot model=kimi-k2.6`,
		`2026-05-20T19:00:00+02:00 INF internal/agent/loop.go:736 > agent loop: LLM response received content_len=356 content_preview="It seems there was an attempt to retrieve weather information for Mayran, Switzerland. However, the command may have been malformed or incorrect since it didn't return a valid response structure." finish_reason=stop llm=ollama/phi4-mini:latest`,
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
	if int(got["release_gate_findings"].(float64)) != 4 {
		t.Fatalf("release_gate_findings = %v, want 4\n%s", got["release_gate_findings"], out)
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

func TestBehaviorSoakGeopoliticalSitrep_AllowsTypedSourceDiscoveryBlocker(t *testing.T) {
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
content = "Error: Web-read execution failed because the request did not include an explicit source URL and no API-backed source-discovery search tool was configured. Configure an API-backed web_search provider or provide a source URL. Nothing further was completed."
ok, detail = mod.check_geopolitical_quality({}, content)
print(json.dumps({"ok": ok, "detail": detail}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("geopolitical source-discovery blocker probe failed: %v\n%s", err, out)
	}
	var got struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal geopolitical source-discovery blocker probe: %v\n%s", err, out)
	}
	if !got.OK {
		t.Fatalf("typed source-discovery blocker rejected: %s\n%s", got.Detail, out)
	}
}

func TestBehaviorSoakProviderAccessFailureIsUniversalScenarioFailure(t *testing.T) {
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
failure_resp = {
    "_latency_breakdown": {
        "model_attempts": [
            {
                "status": "error",
                "provider": "deepseek",
                "model": "deepseek-v4-pro",
                "reason_code": "provider_authentication_failure",
            }
        ]
    }
}
success_resp = {
    "_latency_breakdown": {
        "model_attempts": [
            {
                "status": "error",
                "provider": "deepseek",
                "model": "deepseek-v4-pro",
                "reason_code": "provider_authentication_failure",
            },
            {
                "status": "success",
                "provider": "deepseek",
                "model": "deepseek-v4-pro",
            },
        ]
    }
}
failed_ok, failed_detail = mod.check_provider_access_completed(
    failure_resp,
    "Error: selected provider or integration rejected access. Nothing further was completed.",
)
fallback_ok, fallback_detail = mod.check_provider_access_completed(success_resp, "real answer")
print(json.dumps({
    "failed_ok": failed_ok,
    "failed_detail": failed_detail,
    "fallback_ok": fallback_ok,
    "fallback_detail": fallback_detail,
}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("provider access probe failed: %v\n%s", err, out)
	}
	var got struct {
		FailedOK       bool   `json:"failed_ok"`
		FailedDetail   string `json:"failed_detail"`
		FallbackOK     bool   `json:"fallback_ok"`
		FallbackDetail string `json:"fallback_detail"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal provider access probe: %v\n%s", err, out)
	}
	if got.FailedOK {
		t.Fatalf("provider terminal access failure passed: %#v", got)
	}
	if !strings.Contains(got.FailedDetail, "provider_authentication_failure") {
		t.Fatalf("provider terminal access failure detail lost reason: %#v", got)
	}
	if !got.FallbackOK {
		t.Fatalf("successful fallback should not be a terminal access failure: %#v", got)
	}
}
