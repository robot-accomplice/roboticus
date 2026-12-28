package db

import (
	"context"
	"testing"
)

func TestBuildFrictionReport_EmptyAndWindowClamping(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	r, err := NewRouteQueries(store).BuildFrictionReport(ctx, 0)
	if err != nil {
		t.Fatalf("BuildFrictionReport(0): %v", err)
	}
	if r.WindowHours != defaultFrictionReportHours || r.TotalTurns != 0 {
		t.Fatalf("unexpected empty report: %+v", r)
	}

	rMax, err := NewRouteQueries(store).BuildFrictionReport(ctx, 9999)
	if err != nil {
		t.Fatalf("BuildFrictionReport(9999): %v", err)
	}
	if rMax.WindowHours != maxFrictionReportHours {
		t.Fatalf("WindowHours = %d, want clamped %d", rMax.WindowHours, maxFrictionReportHours)
	}
}

func TestBuildFrictionReport_AggregatesLatencyContextChatterAndFailures(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id) VALUES ('sess-1', 'default')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	for _, tid := range []string{"t1", "t2", "t3"} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO turns (id, session_id) VALUES (?, 'sess-1')`, tid); err != nil {
			t.Fatalf("insert turn %s: %v", tid, err)
		}
	}

	insertDiag := func(id, turnID, status string, totalMs, infMs, fwMs, tools, retries, fallbacks, replays, assembled, schema int64, ctxP, resP, diag string) {
		t.Helper()
		_, err := store.ExecContext(ctx,
			`INSERT INTO turn_diagnostics (
				id, turn_id, session_id, channel, status, final_model, final_provider,
				total_ms, total_inference_ms, framework_stage_ms,
				tool_call_count, guard_retry_count, fallback_count, replay_suppression_count,
				context_pressure, resource_pressure,
				request_assembled_tokens, request_tool_schema_tokens,
				primary_diagnosis, created_at
			) VALUES (?, ?, 'sess-1', 'telegram', ?, 'gemma-4', 'llama-cpp', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, datetime('now', '-1 hours'))`,
			id, turnID, status, totalMs, infMs, fwMs, tools, retries, fallbacks, replays, ctxP, resP, assembled, schema, diag)
		if err != nil {
			t.Fatalf("insert turn_diagnostics %s: %v", id, err)
		}
	}

	insertDiag("d1", "t1", "ok", 1000, 800, 150, 2, 0, 0, 0, 4000, 1200, "medium", "low", "")
	insertDiag("d2", "t2", "ok", 3000, 2600, 200, 4, 1, 0, 1, 8000, 1600, "high", "low", "guard_retry")
	insertDiag("d3", "t3", "error", 5000, 4500, 300, 1, 2, 1, 0, 12000, 2000, "critical", "high", "guard_retry")

	// Insert tool calls: one success (ignored), two failures, one denial.
	for _, tc := range []struct {
		id, turnID, name, status string
	}{
		{"tc1", "t1", "read_file", "success"},
		{"tc2", "t2", "scoped_cli", "denied"},
		{"tc3", "t3", "web_fetch", "error"},
		{"tc4", "t3", "web_fetch", "error"},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, created_at)
			 VALUES (?, ?, ?, '{}', 'out', ?, 50, datetime('now', '-1 hours'))`,
			tc.id, tc.turnID, tc.name, tc.status); err != nil {
			t.Fatalf("insert tool_calls %s: %v", tc.id, err)
		}
	}

	r, err := NewRouteQueries(store).BuildFrictionReport(ctx, 24)
	if err != nil {
		t.Fatalf("BuildFrictionReport: %v", err)
	}
	if r.TotalTurns != 3 || r.NonOKTurns != 1 {
		t.Errorf("turns = %d/%d, want 3/1", r.TotalTurns, r.NonOKTurns)
	}
	if r.TotalMsP50 != 3000 || r.TotalMsMax != 5000 {
		t.Errorf("latency P50=%d max=%d, want 3000/5000", r.TotalMsP50, r.TotalMsMax)
	}
	if r.GuardRetryTurns != 2 || r.GuardRetryTotal != 3 {
		t.Errorf("guard retries = %d turns / %d total, want 2/3", r.GuardRetryTurns, r.GuardRetryTotal)
	}
	if r.FallbackTurns != 1 || r.FallbackTotal != 1 || r.ReplaySuppressionTotal != 1 {
		t.Errorf("fallbacks=%d/%d replays=%d, want 1/1/1", r.FallbackTurns, r.FallbackTotal, r.ReplaySuppressionTotal)
	}
	if r.ContextPressureTurns != 2 || r.ResourcePressureTurns != 1 {
		t.Errorf("pressure ctx=%d res=%d, want 2/1", r.ContextPressureTurns, r.ResourcePressureTurns)
	}
	if r.AvgAssembledTokens != 8000 || r.MaxAssembledTokens != 12000 {
		t.Errorf("assembled tokens avg=%d max=%d, want 8000/12000", r.AvgAssembledTokens, r.MaxAssembledTokens)
	}
	if r.AvgToolSchemaTokens != 1600 || r.MaxToolSchemaTokens != 2000 {
		t.Errorf("schema tokens avg=%d max=%d, want 1600/2000", r.AvgToolSchemaTokens, r.MaxToolSchemaTokens)
	}
	if r.AvgToolsPerOKTurn != 3.0 || r.MaxToolsPerOKTurn != 4 {
		t.Errorf("tool chatter avg=%.2f max=%d, want 3.00/4", r.AvgToolsPerOKTurn, r.MaxToolsPerOKTurn)
	}
	if len(r.DiagnosisClusters) != 1 || r.DiagnosisClusters[0].Diagnosis != "guard_retry" || r.DiagnosisClusters[0].Count != 2 {
		t.Errorf("unexpected diagnosis clusters: %+v", r.DiagnosisClusters)
	}
	if len(r.ToolIssues) != 2 || r.ToolIssues[0].ToolName != "web_fetch" || r.ToolIssues[0].Count != 2 {
		t.Errorf("unexpected tool issues: %+v", r.ToolIssues)
	}
}
