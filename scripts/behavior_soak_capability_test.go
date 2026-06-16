// Code organization: test file split by responsibility (~500-line cap).
package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
