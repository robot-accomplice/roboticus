package turndiag

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

// testFlushTimeout equals the balance probe budget. A flush budget no larger than the probe
// budget is the case where a probe that runs on the write's budget starves the write.
const testFlushTimeout = balanceProbeBudget

func TestStoreTurnDiagnostics_PersistsRecorderOnce(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-1", "telegram")
	dr.RecordEvent("fallback_triggered", "error",
		"primary model failed and fallback was used",
		"The system had to switch models for this turn.",
		map[string]any{"reason_code": "provider_timeout"},
	)

	sink.Flush(context.Background(), dr)
	sink.Flush(context.Background(), dr)

	var summaryCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, "turn-1",
	).Scan(&summaryCount); err != nil {
		t.Fatalf("count turn_diagnostics: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows = %d, want 1", summaryCount)
	}

	var eventCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ?`, "turn-1",
	).Scan(&eventCount); err != nil {
		t.Fatalf("count turn_diagnostic_events: %v", err)
	}
	if eventCount != 1 {
		t.Fatalf("turn_diagnostic_events rows = %d, want 1", eventCount)
	}

	sink.Flush(context.Background(), dr)

	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, "turn-1",
	).Scan(&summaryCount); err != nil {
		t.Fatalf("recount turn_diagnostics: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows after redundant flush = %d, want 1", summaryCount)
	}
}

func TestStoreTurnDiagnostics_PersistsEvenWhenCallerContextCanceled(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-cancel", "turn-cancel", "api")
	dr.RecordEvent("fallback_triggered", "error",
		"primary model failed and fallback was used",
		"The system had to switch models for this turn.",
		map[string]any{"reason_code": "provider_timeout"},
	)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	sink.Flush(ctx, dr)

	var summaryCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, "turn-cancel",
	).Scan(&summaryCount); err != nil {
		t.Fatalf("count turn_diagnostics: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows = %d, want 1", summaryCount)
	}
}

func TestStoreTurnDiagnostics_UpdatesSummaryAndAppendsEventsAcrossFlushes(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-2", "telegram")
	dr.RecordEvent("context_pressure_assessed", "ok",
		"context pressure assessed before inference",
		"Checked request size before inference.",
		map[string]any{"context_pressure": "high"},
	)
	sink.Flush(context.Background(), dr)

	dr.SetSummaryField("final_model", "openai/gpt-4o-mini")
	dr.SetSummaryField("final_provider", "openrouter")
	dr.IncrementSummaryCounter("fallback_count", 1)
	dr.RecordEvent("fallback_triggered", "error",
		"primary model failed and fallback was used",
		"The system had to switch models for this turn.",
		map[string]any{"reason_code": "provider_timeout"},
	)
	sink.Flush(context.Background(), dr)

	var summaryCount int
	var fallbackCount int
	var finalModel string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*), COALESCE(MAX(fallback_count), 0), COALESCE(MAX(final_model), '') FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-2",
	).Scan(&summaryCount, &fallbackCount, &finalModel); err != nil {
		t.Fatalf("query updated summary: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows = %d, want 1", summaryCount)
	}
	if fallbackCount != 1 {
		t.Fatalf("fallback_count = %d, want 1", fallbackCount)
	}
	if finalModel != "openai/gpt-4o-mini" {
		t.Fatalf("final_model = %q, want openai/gpt-4o-mini", finalModel)
	}

	var eventCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ?`, "turn-2",
	).Scan(&eventCount); err != nil {
		t.Fatalf("query updated event count: %v", err)
	}
	if eventCount != 2 {
		t.Fatalf("turn_diagnostic_events rows = %d, want 2", eventCount)
	}
}
