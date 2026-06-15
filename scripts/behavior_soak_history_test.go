package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBehaviorSoakHistoryScript_TracksModelTierLatencyAndRetries(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	tmp := t.TempDir()
	reportPath := filepath.Join(tmp, "behavior-soak.json")
	outPath := filepath.Join(tmp, "history.json")
	writeBehaviorSoakReportFixture(t, reportPath)

	scriptPath := filepath.Join(testDir, "behavior_soak_history.py")
	cmd := exec.Command("python3", scriptPath, "--release", "1.1.0", "--out", outPath, reportPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("history script failed: %v\n%s", err, out)
	}
	var history struct {
		Runs []struct {
			Release                 string         `json:"release"`
			ModelTier               string         `json:"model_tier"`
			ModelRoute              string         `json:"model_route"`
			RetryModelCallWaits     int            `json:"retry_model_call_waits"`
			MultiStepModelCallWaits int            `json:"multi_step_model_call_waits"`
			AvgAggregateLatencyMS   float64        `json:"avg_aggregate_latency_ms"`
			AvgModelLatencyMS       float64        `json:"avg_model_latency_ms"`
			AvgFrameworkLatencyMS   float64        `json:"avg_framework_latency_ms"`
			AvgToolLatencyMS        float64        `json:"avg_tool_latency_ms"`
			AvgGuardRetries         float64        `json:"avg_guard_retries"`
			AvgVerifierRetries      float64        `json:"avg_verifier_retries"`
			MaxLocalModelCPU        float64        `json:"max_local_model_process_cpu_pct"`
			PrimaryContributors     map[string]int `json:"primary_latency_contributors"`
		} `json:"runs"`
	}
	rawHistory, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	if err := json.Unmarshal(rawHistory, &history); err != nil {
		t.Fatalf("unmarshal history: %v\n%s", err, rawHistory)
	}
	if len(history.Runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(history.Runs))
	}
	run := history.Runs[0]
	if run.Release != "1.1.0" {
		t.Fatalf("release = %q", run.Release)
	}
	if run.ModelTier != "local" {
		t.Fatalf("model_tier = %q, want local", run.ModelTier)
	}
	if run.ModelRoute != "ollama/phi4-mini:latest" {
		t.Fatalf("model_route = %q", run.ModelRoute)
	}
	if run.RetryModelCallWaits != 0 || run.MultiStepModelCallWaits != 1 {
		t.Fatalf("pressure = retry %d multi %d", run.RetryModelCallWaits, run.MultiStepModelCallWaits)
	}
	if run.AvgAggregateLatencyMS != 121000 || run.AvgModelLatencyMS != 119000 || run.AvgFrameworkLatencyMS != 1600 || run.AvgToolLatencyMS != 800 {
		t.Fatalf("latency averages = aggregate %.1f model %.1f framework %.1f tool %.1f", run.AvgAggregateLatencyMS, run.AvgModelLatencyMS, run.AvgFrameworkLatencyMS, run.AvgToolLatencyMS)
	}
	if run.AvgGuardRetries != 0 || run.AvgVerifierRetries != 0 {
		t.Fatalf("retry averages = guard %.1f verifier %.1f", run.AvgGuardRetries, run.AvgVerifierRetries)
	}
	if run.MaxLocalModelCPU != 102.5 {
		t.Fatalf("max local CPU = %.1f", run.MaxLocalModelCPU)
	}
	if run.PrimaryContributors["model"] != 1 {
		t.Fatalf("primary contributors = %#v", run.PrimaryContributors)
	}
}

// writeBehaviorSoakReportFixture marshals a representative two-result
// behavior-soak report (one local-model run with full latency/contention
// breakdown, one shortcut run) and writes it to path for the history script.
func writeBehaviorSoakReportFixture(t *testing.T, path string) {
	t.Helper()
	report := map[string]any{
		"generated_at": "2026-05-22T14:04:50Z",
		"git_commit":   "abc123",
		"git_dirty":    false,
		"total":        2,
		"passed":       2,
		"failed":       0,
		"models_seen":  []any{"ollama/phi4-mini:latest"},
		"log_monitor": map[string]any{
			"release_gate_findings":     0,
			"stress_only_findings":      1,
			"attribution_only_findings": 0,
			"counts_by_category": map[string]any{
				"retry_model_call_wait":      0,
				"multi_step_model_call_wait": 1,
			},
		},
		"results": []any{
			map[string]any{
				"name":                        "weather_current_info",
				"passed":                      true,
				"latency_s":                   241.8,
				"final_model":                 "phi4-mini:latest",
				"final_provider":              "ollama",
				"aggregate_latency_ms":        241800,
				"model_latency_ms":            238000,
				"framework_latency_ms":        3000,
				"tool_execution_total_ms":     800,
				"primary_latency_contributor": "model",
				"guard_retry_count":           0,
				"verifier_retry_count":        0,
				"model_attempt_count":         1,
				"model_attempt_error_count":   0,
				"resource_contention": map[string]any{
					"max_load1_per_cpu":               0.25,
					"min_memory_available_pct":        55.0,
					"max_local_model_process_cpu_pct": 102.5,
				},
				"latency_breakdown": map[string]any{
					"model_attempts": []any{
						map[string]any{
							"provider": "ollama",
							"model":    "phi4-mini:latest",
							"status":   "success",
							"is_local": true,
						},
					},
				},
			},
			map[string]any{
				"name":                      "acknowledgement_sla",
				"passed":                    true,
				"latency_s":                 0.2,
				"aggregate_latency_ms":      200,
				"model_latency_ms":          0,
				"framework_latency_ms":      200,
				"guard_retry_count":         0,
				"verifier_retry_count":      0,
				"model_attempt_count":       0,
				"model_attempt_error_count": 0,
			},
		},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}
