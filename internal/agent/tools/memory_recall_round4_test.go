package tools

import (
	"context"
	"strings"
	"sync"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func TestCapRecallOutput(t *testing.T) {
	big := strings.Repeat("a", core.DefaultMemoryRecallMaxOutputBytes+500)
	got := capRecallOutput(big, 0)
	if !strings.Contains(got, "truncated at") {
		t.Fatalf("expected default truncation, got len=%d", len(got))
	}
	if len(got) >= len(big) {
		t.Fatalf("expected truncated output smaller than input")
	}

	unlimited := capRecallOutput(big, -1)
	if unlimited != big {
		t.Fatalf("negative cap must disable truncation")
	}

	custom := capRecallOutput(strings.Repeat("b", 300), 100)
	if !strings.Contains(custom, "truncated at 100 of 300 bytes") {
		t.Fatalf("expected custom 100-byte truncation, got %q", custom)
	}
}

func TestMemoryRecall_DeduplicatesRepeatedToolCallIDInSameTurn(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'k1')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id, status, created_at) VALUES ('t1', 's1', 'completed', 1)`); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	if _, err := store.ExecContext(ctx, `
INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, created_at)
VALUES ('t1:tc-dup-1', 't1', 'read_file', '{}', 'stored tool payload from earlier in turn', 'success', 1)`); err != nil {
		t.Fatalf("seed tool result: %v", err)
	}

	var dedup sync.Map
	tctx := &Context{SessionID: "s1", RecalledToolCallIDs: &dedup}
	tool := NewMemoryRecallToolWithOptions(store, 0, 4096)

	res1, err := tool.Execute(ctx, `{"tool_call_id":"tc-dup-1"}`, tctx)
	if err != nil {
		t.Fatalf("first recall: %v", err)
	}
	if !strings.Contains(res1.Output, "stored tool payload") {
		t.Fatalf("first recall should return payload, got %q", res1.Output)
	}

	res2, err := tool.Execute(ctx, `{"tool_call_id":"tc-dup-1"}`, tctx)
	if err != nil {
		t.Fatalf("second recall: %v", err)
	}
	if !strings.Contains(res2.Output, "Already retrieved tool_call_id") {
		t.Fatalf("second recall of same tool_call_id must return dedup pointer, got %q", res2.Output)
	}
}
