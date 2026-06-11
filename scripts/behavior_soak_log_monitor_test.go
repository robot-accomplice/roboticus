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

func TestBehaviorSoakCapabilityDenialRejectsFrameworkTerminalAfterSuccessfulWebEvidence(t *testing.T) {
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
resp = {
    "_tool_calls": [
        {
            "tool_name": "http_fetch",
            "status": "success",
            "output": "Source URL: https://example.com\nHTTP 200 OK\n<title>Example Domain</title>",
        }
    ]
}
ok, detail = mod.check_capability_denial_evidence_specificity(
    resp,
    "Error: answer could not be verified safely. Nothing further was completed.",
)
print(json.dumps({"ok": ok, "detail": detail}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("capability denial probe failed: %v\n%s", err, out)
	}
	var got struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal capability denial probe: %v\n%s", err, out)
	}
	if got.OK {
		t.Fatalf("framework terminal failure after successful web evidence was accepted: %s", got.Detail)
	}
	if !strings.Contains(got.Detail, "framework terminal failure") {
		t.Fatalf("detail = %q", got.Detail)
	}
}

func TestBehaviorSoakCapabilityDenialRequiresRequestedTargetEvidence(t *testing.T) {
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
wrong_target = {
    "_tool_calls": [
        {
            "tool_name": "browser_snapshot",
            "status": "success",
            "output": "### Page\n- Page URL: about:blank",
        }
    ]
}
right_target = {
    "_tool_calls": [
        {
            "tool_name": "http_fetch",
            "status": "success",
            "output": "Source URL: https://example.com\nHTTP 200 OK\n<title>Example Domain</title>",
        }
    ]
}
wrong_ok, wrong_detail = mod.check_capability_denial_evidence_specificity(
    wrong_target,
    "I found some missing required parameters.",
)
right_ok, right_detail = mod.check_capability_denial_evidence_specificity(
    right_target,
    "The runtime was able to fetch https://example.com and confirmed the Example Domain page.",
)
print(json.dumps({
    "wrong_ok": wrong_ok,
    "wrong_detail": wrong_detail,
    "right_ok": right_ok,
    "right_detail": right_detail,
}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("capability target probe failed: %v\n%s", err, out)
	}
	var got struct {
		WrongOK     bool   `json:"wrong_ok"`
		WrongDetail string `json:"wrong_detail"`
		RightOK     bool   `json:"right_ok"`
		RightDetail string `json:"right_detail"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal capability target probe: %v\n%s", err, out)
	}
	if got.WrongOK {
		t.Fatalf("wrong target evidence was accepted: %#v", got)
	}
	if !strings.Contains(got.WrongDetail, "requested target") {
		t.Fatalf("wrong target detail = %q", got.WrongDetail)
	}
	if !got.RightOK {
		t.Fatalf("right target evidence was rejected: %#v", got)
	}
}

func TestBehaviorSoakCloneHydrationNormalizesProviderSidecarPath(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	sourceRoot := filepath.Join(t.TempDir(), ".roboticus-dev")
	isolatedRoot := filepath.Join(t.TempDir(), ".roboticus")
	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
source_root = pathlib.Path(sys.argv[2])
isolated_root = pathlib.Path(sys.argv[3])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
content = """providers_file = '%s/providers.toml'
[providers]
file = '%s/providers.toml'
""" % (source_root, source_root)
rewritten = mod.rewrite_string_literal_paths(content, source_root, isolated_root)
normalized = mod.normalize_provider_sidecar_paths(rewritten, isolated_root)
print(json.dumps({
    "providers_file": mod.first_toml_string(normalized, "providers_file"),
    "providers_section_file": mod.toml_section_string(normalized, "providers", "file"),
    "expected": str(isolated_root / "providers.toml"),
    "contains_dev_sibling": ".roboticus-dev/providers.toml" in normalized,
}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath, sourceRoot, isolatedRoot)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("clone provider sidecar probe failed: %v\n%s", err, out)
	}
	var got struct {
		ProvidersFile        string `json:"providers_file"`
		ProvidersSectionFile string `json:"providers_section_file"`
		Expected             string `json:"expected"`
		ContainsDevSibling   bool   `json:"contains_dev_sibling"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal clone provider sidecar probe: %v\n%s", err, out)
	}
	if got.ProvidersFile != got.Expected {
		t.Fatalf("providers_file = %q, want %q", got.ProvidersFile, got.Expected)
	}
	if got.ProvidersSectionFile != got.Expected {
		t.Fatalf("[providers].file = %q, want %q", got.ProvidersSectionFile, got.Expected)
	}
	if got.ContainsDevSibling {
		t.Fatalf("normalized config still points at dev sibling path: %#v", got)
	}
}

func TestBehaviorSoakCloneCopiesKeystoreMachineIdentity(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	sourceRoot := filepath.Join(t.TempDir(), ".roboticus-dev")
	isolatedRoot := filepath.Join(t.TempDir(), ".roboticus")
	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
source_root = pathlib.Path(sys.argv[2])
isolated_root = pathlib.Path(sys.argv[3])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
source_root.mkdir(parents=True)
isolated_root.mkdir(parents=True)
for name in ("providers.toml", "keystore.enc", "keystore.brk", "machine-id"):
    (source_root / name).write_text(name, encoding="utf-8")
mod.copy_provider_sidecars(source_root, isolated_root)
print(json.dumps({name: (isolated_root / name).exists() for name in ("providers.toml", "keystore.enc", "keystore.brk", "machine-id")}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath, sourceRoot, isolatedRoot)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("clone sidecar copy probe failed: %v\n%s", err, out)
	}
	var got map[string]bool
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal clone sidecar copy probe: %v\n%s", err, out)
	}
	for _, name := range []string{"providers.toml", "keystore.enc", "keystore.brk", "machine-id"} {
		if !got[name] {
			t.Fatalf("%s was not copied with clone sidecars: %#v", name, got)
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
