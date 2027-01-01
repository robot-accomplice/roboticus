package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
)

func TestGetFrictionReportTool_EmptyAndFormattedReport(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "friction.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	tool := NewGetFrictionReportTool(store)
	if tool.Name() != "get_friction_report" || tool.Risk() != RiskSafe || !tool.ParallelSafe() {
		t.Fatalf("unexpected tool metadata: name=%q risk=%v parallel=%v", tool.Name(), tool.Risk(), tool.ParallelSafe())
	}

	res, err := tool.Execute(context.Background(), `{"hours": 12}`, nil)
	if err != nil {
		t.Fatalf("Execute empty: %v", err)
	}
	if !strings.Contains(res.Output, "last 12h") || !strings.Contains(res.Output, "no recorded turns") {
		t.Errorf("unexpected empty output: %q", res.Output)
	}

	_, err = store.ExecContext(context.Background(),
		`INSERT INTO turn_diagnostics (
			id, turn_id, session_id, channel, status, final_model, final_provider,
			total_ms, total_inference_ms, framework_stage_ms,
			tool_call_count, guard_retry_count, fallback_count, replay_suppression_count,
			context_pressure, resource_pressure,
			request_assembled_tokens, request_tool_schema_tokens,
			primary_diagnosis, created_at
		) VALUES ('d1', 'turn-abc', 's1', 'telegram', 'ok', 'gemma-4', 'llama-cpp',
		          2500, 2200, 120, 3, 1, 0, 0, 'high', 'low', 6400, 1500, 'slow_local_model', datetime('now', '-1 hours'))`)
	if err != nil {
		t.Fatalf("insert turn_diagnostics: %v", err)
	}

	res, err = tool.Execute(context.Background(), `{}`, nil)
	if err != nil {
		t.Fatalf("Execute populated: %v", err)
	}
	for _, want := range []string{
		"Systemic Friction Report (last 24h):",
		"1 total, 0 non-ok",
		"P50=2500ms",
		"assembled_tokens avg=6400 max=6400",
		"avg=3.00 tools/turn, max=3",
		"slow_local_model: 1 (samples: turn-abc)",
	} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("report missing %q:\n%s", want, res.Output)
		}
	}
}
