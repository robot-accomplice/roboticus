package tracestate

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/db"
)

func TestTurnDiagnosticsStats_AggregatesSlicesOutliersAndIsContentFree(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	const secretPrompt = "TOP_SECRET_USER_PROMPT_9981"
	const secretNarrative = "PRIVATE_ANSWER_TEXT_7742"

	insertRow := func(id, channel, status, model string, totalMs, infMs, toolMs, fwMs, resMs int64) {
		t.Helper()
		_, err := store.ExecContext(ctx, `
			INSERT INTO turn_diagnostics (
				id, turn_id, session_id, channel, status, final_model, final_provider,
				total_ms, inference_attempts, total_inference_ms, max_attempt_ms,
				tool_ms, framework_stage_ms, residual_ms,
				request_messages_json, user_narrative, operator_narrative
			) VALUES (?, ?, 'sess-1', ?, ?, ?, 'local', ?, 1, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, "turn-"+id, channel, status, model, totalMs, infMs, infMs, toolMs, fwMs, resMs,
			`[{"role":"user","content":"`+secretPrompt+`"}]`, secretNarrative, secretNarrative,
		)
		if err != nil {
			t.Fatalf("insert turn_diagnostics %s: %v", id, err)
		}
	}

	// 3 normal turns + 1 framework-share outlier (22s total, 20s framework -> 90.9%).
	insertRow("1", "telegram", "ok", "qwen3.6", 1000, 800, 100, 80, 20)
	insertRow("2", "telegram", "ok", "qwen3.6", 2000, 1600, 200, 150, 50)
	insertRow("3", "api", "failed", "gemma4", 3000, 2500, 300, 150, 50)
	insertRow("4", "api", "ok", "gemma4", 22000, 1500, 500, 19500, 500)

	stats, err := TurnDiagnosticsStats(ctx, store, "7d")
	if err != nil {
		t.Fatalf("TurnDiagnosticsStats: %v", err)
	}

	if stats["total_turns"] != 4 {
		t.Fatalf("total_turns = %v, want 4", stats["total_turns"])
	}
	if stats["content_free"] != true {
		t.Fatalf("content_free = %v, want true", stats["content_free"])
	}

	pct := stats["percentiles"].(map[string]any)
	totalPct := pct["total_ms"].(map[string]any)
	if totalPct["p50"] != int64(2000) || totalPct["max"] != int64(22000) {
		t.Fatalf("total_ms percentiles = %+v, want p50=2000 max=22000", totalPct)
	}

	byChannel := stats["by_channel"].(map[string]any)
	if _, ok := byChannel["telegram"]; !ok {
		t.Fatalf("by_channel missing telegram: %+v", byChannel)
	}
	if _, ok := byChannel["api"]; !ok {
		t.Fatalf("by_channel missing api: %+v", byChannel)
	}

	byStatus := stats["by_status"].(map[string]int)
	if byStatus["ok"] != 3 || byStatus["failed"] != 1 {
		t.Fatalf("by_status = %+v, want ok=3 failed=1", byStatus)
	}

	outliers := stats["framework_outliers"].([]map[string]any)
	if len(outliers) != 1 {
		t.Fatalf("expected 1 framework outlier, got %d (%+v)", len(outliers), outliers)
	}
	if outliers[0]["total_ms"] != int64(22000) {
		t.Fatalf("outlier total_ms = %v, want 22000", outliers[0]["total_ms"])
	}

	// Content-free proof: serialized JSON must contain zero user prompt or narrative text.
	raw, err := json.Marshal(stats)
	if err != nil {
		t.Fatalf("marshal stats: %v", err)
	}
	body := string(raw)
	if strings.Contains(body, secretPrompt) || strings.Contains(body, secretNarrative) {
		t.Fatalf("TurnDiagnosticsStats leaked user content into serialized aggregate: %s", body)
	}
}
