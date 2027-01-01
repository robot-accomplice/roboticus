package memory

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

// Regression for the cron-job confabulation root cause: tool outputs recording
// volatile state mutations, failures, empty results, or transport noise must not
// be persisted as durable recallable memory (where retrieval later resurfaces
// them as current facts). Substantive observations must still be stored.
func TestShouldSkipVolatileToolEventMemory(t *testing.T) {
	skip := []string{
		`cron: Created cron job "run-health-check-and" (id=4f85d72a)`,
		"cron: Deleted cron job daily_security_briefing",
		"task: cancelled task t-bounty-1",
		"Error: tool unavailable",
		"search_memories: No memories found matching 'x'",
		"list-skills: [Tool list-available-skills rejected]: disabled",
		"write_file: [Tool write_file suppressed]: duplicate replay of a successful side-effecting call was blocked",
		"glob_files: Error: Not run. Tool glob_files returned the same result 3 times in a row. Stop repeating it.",
		"bash: Error: Policy denied for command",
		"http_fetch: HTTP/1.1 200 OK\nServer: cloudflare",
		"HTTP 200 OK",
		"",
	}
	for _, s := range skip {
		if !shouldSkipVolatileToolEventMemory(s) {
			t.Errorf("expected volatile/noise tool event to be skipped: %q", s)
		}
	}
	keep := []string{
		"http_fetch: The current ETH price is $2000 per CoinGecko.",
		"get_weather: Geneva is 12C and raining this afternoon.",
		"read_records: The user's stored seat preference is 14C.",
	}
	for _, s := range keep {
		if shouldSkipVolatileToolEventMemory(s) {
			t.Errorf("substantive observation must NOT be skipped: %q", s)
		}
	}
}

func TestIngestTurn_SkipsSuppressedToolCallStoresSubstantiveCall(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	mgr := NewManager(DefaultConfig(), store)
	sess := session.New("sess-normal", "default", "system")
	sess.AddUserMessage("Check the weather and write a file.")
	sess.AddAssistantMessage("Checking.", []llm.ToolCall{
		{ID: "c1", Function: llm.ToolCallFunc{Name: "get_weather", Arguments: `{}`}},
		{ID: "c2", Function: llm.ToolCallFunc{Name: "write_file", Arguments: `{}`}},
	})
	sess.AddToolResult("c1", "get_weather", "Geneva is 12C and raining this afternoon.", false)
	sess.AddToolResult("c2", "write_file", "[Tool write_file suppressed]: duplicate replay of a successful side-effecting call was blocked", true)
	sess.AddAssistantMessage("Geneva is 12C and raining.", nil)

	mgr.IngestTurn(ctx, sess)

	rows, err := store.QueryContext(ctx, `SELECT content FROM episodic_memory WHERE classification = 'tool_event'`)
	if err != nil {
		t.Fatalf("query episodic_memory: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var contents []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatalf("scan: %v", err)
		}
		contents = append(contents, c)
	}
	joined := strings.Join(contents, "\n")
	if !strings.Contains(joined, "Geneva is 12C") {
		t.Fatalf("expected substantive tool event to be stored, got: %q", joined)
	}
	if strings.Contains(joined, "suppressed") {
		t.Fatalf("suppressed tool call must not be stored in episodic_memory, got: %q", joined)
	}
}

func TestRetriever_FiltersBenchmarkSessionMemoriesInBenchmarkTurns(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "bench.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	exec := func(q string) {
		t.Helper()
		if _, err := store.ExecContext(ctx, q); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('sess-bench-1', 'default', 'benchmark:sess-bench-1', 'active')`)
	exec(`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('sess-chat-1', 'default', 'operator:1', 'active')`)
	exec(`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
	      VALUES ('ep-bench-1', 'episode_summary', 'write_file: wrote secret_benchmark_file.go', 7, 'active')`)
	exec(`INSERT INTO episode_summary_log (message_id, session_id, status, attempts, episodic_id)
	      VALUES ('m-bench-1', 'sess-bench-1', 'ok', 1, 'ep-bench-1')`)
	exec(`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
	      VALUES ('ep-chat-1', 'episode_summary', 'Production deployment uses blue-green rollout', 7, 'active')`)
	exec(`INSERT INTO episode_summary_log (message_id, session_id, status, attempts, episodic_id)
	      VALUES ('m-chat-1', 'sess-chat-1', 'ok', 1, 'ep-chat-1')`)

	ret := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	benchCtx := core.WithSessionID(core.WithChannelLabel(ctx, "benchmark"), "sess-bench-2")
	got := ret.Retrieve(benchCtx, "sess-bench-2", "secret_benchmark_file deployment", 1000)

	if strings.Contains(got, "secret_benchmark_file.go") {
		t.Fatalf("benchmark turn retrieved prior benchmark session memory into system prompt:\n%s", got)
	}
	if !strings.Contains(got, "blue-green rollout") {
		t.Fatalf("benchmark turn should still retrieve non-benchmark fixture memory, got:\n%s", got)
	}
}
