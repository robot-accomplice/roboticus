package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

func TestMemoryRecall_BenchmarkTurnCannotRecallPriorBenchmarkMemoriesAndRecordsSourceTurnID(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}

	// Seed a legacy benchmark run's session, turn, and episode_summary row.
	exec(`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('sess-bench-run1', 'default', 'benchmark:sess-bench-run1', 'active')`)
	exec(`INSERT INTO turns (id, session_id) VALUES ('turn-bench-run1', 'sess-bench-run1')`)
	exec(`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
	      VALUES ('ep-bench-1', 'episode_summary', 'Asked: Design a capability-based security model | Answered: Prior Nemotron run answer', 8, 'active')`)
	exec(`INSERT INTO episode_summary_log (message_id, session_id, status, attempts, episodic_id)
	      VALUES ('msg-bench-1', 'sess-bench-run1', 'ok', 1, 'ep-bench-1')`)

	// Seed a non-benchmark (principal / fixture) memory from a normal chat turn.
	exec(`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('sess-chat-1', 'default', 'telegram:user-1', 'active')`)
	exec(`INSERT INTO turns (id, session_id) VALUES ('turn-chat-1', 'sess-chat-1')`)
	exec(`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
	      VALUES ('ep-chat-1', 'episode_summary', 'Asked: What is the capability token TTL? | Answered: Capability tokens expire in 15 minutes.', 8, 'active')`)
	exec(`INSERT INTO episode_summary_log (message_id, session_id, status, attempts, episodic_id)
	      VALUES ('msg-chat-1', 'sess-chat-1', 'ok', 1, 'ep-chat-1')`)

	tool := NewMemoryRecallTool(store)
	benchCtx := &Context{
		SessionID: "sess-bench-run2",
		Channel:   "benchmark",
	}

	// 1. Topic recall from a second benchmark run must NOT return ep-bench-1.
	res, err := tool.Execute(ctx, `{"query":"capability"}`, benchCtx)
	if err != nil {
		t.Fatalf("Execute topic recall: %v", err)
	}
	if strings.Contains(res.Output, "ep-bench-1") || strings.Contains(res.Output, "Prior Nemotron run answer") {
		t.Fatalf("benchmark run 2 recalled prior benchmark run 1 memory: %s", res.Output)
	}
	if !strings.Contains(res.Output, "ep-chat-1") {
		t.Fatalf("expected non-benchmark/fixture memory ep-chat-1 to remain recallable, got: %s", res.Output)
	}

	// 2. Recalled metadata must carry source_turn_id for contamination tracing.
	origins := ParseRecalledMemoryOrigins(res.Metadata)
	if len(origins) != 1 {
		t.Fatalf("expected 1 recalled memory origin, got %d (%+v)", len(origins), origins)
	}
	if origins[0].MemoryID != "ep-chat-1" || origins[0].SourceTurnID != "turn-chat-1" || origins[0].SourceSessionID != "sess-chat-1" {
		t.Fatalf("unexpected recalled memory origin: %+v", origins[0])
	}

	// 3. Direct recall by memory_id of another benchmark run's row must also be blocked.
	byIDRes, err := tool.Execute(ctx, `{"memory_id":"ep-bench-1"}`, benchCtx)
	if err != nil {
		t.Fatalf("Execute recall by id: %v", err)
	}
	if strings.Contains(byIDRes.Output, "Prior Nemotron run answer") {
		t.Fatalf("benchmark run 2 recalled prior benchmark row by id: %s", byIDRes.Output)
	}
}
