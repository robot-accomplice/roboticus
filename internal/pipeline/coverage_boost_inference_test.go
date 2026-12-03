// Code organization: test file split from coverage_boost_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"errors"
	"testing"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/trace"
	"kopos/testutil"
)

// ---------------------------------------------------------------------------
// pipeline.go — guardOutcome, storeTraceWithArtifacts
// ---------------------------------------------------------------------------

func TestGuardOutcome_NoGuards(t *testing.T) {
	pipe := &Pipeline{}
	outcome := &Outcome{Content: "hello"}
	result := pipe.guardOutcome(&pipelineContext{cfg: Config{GuardSet: guards.GuardSetFull}}, outcome)
	if result.Content != "hello" {
		t.Error("no guards should pass through")
	}
}

func TestGuardOutcome_WithGuards(t *testing.T) {
	pipe := &Pipeline{guards: guards.NewSource(guards.DefaultGuardChain())}
	outcome := &Outcome{Content: "valid response"}
	result := pipe.guardOutcome(&pipelineContext{cfg: Config{GuardSet: guards.GuardSetFull}}, outcome)
	if result == nil {
		t.Fatal("should return outcome")
	}
}

func TestGuardOutcome_GuardSetNone(t *testing.T) {
	pipe := &Pipeline{guards: guards.NewSource(guards.DefaultGuardChain())}
	outcome := &Outcome{Content: "anything"}
	result := pipe.guardOutcome(&pipelineContext{cfg: Config{GuardSet: guards.GuardSetNone}}, outcome)
	if result.Content != "anything" {
		t.Error("GuardSetNone should pass through")
	}
}

func TestGuardOutcome_NilOutcome(t *testing.T) {
	pipe := &Pipeline{guards: guards.NewSource(guards.DefaultGuardChain())}
	result := pipe.guardOutcome(&pipelineContext{cfg: Config{GuardSet: guards.GuardSetFull}}, nil)
	if result != nil {
		t.Error("nil outcome should return nil")
	}
}

func TestStoreTraceWithArtifacts_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := &Pipeline{store: store}
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("test")
	tr.EndSpan("ok")

	// A NIL store first: trace persistence is best-effort telemetry and must never take down a turn,
	// so there is nowhere to write and the call is a no-op. This used to be its own test, which
	// could not fail -- with no store there is nothing to observe. It belongs here, where the very
	// next lines prove the same call DOES write when a store exists.
	(&Pipeline{store: nil}).storeTraceWithArtifacts(context.Background(), tr, "s1", "turn-1", "api", nil)

	// The trace must actually land. A pipeline_traces row is the recorded state an RCA reads to see
	// which stage ran and how long it took, so a silently dropped trace is a hole in the evidence,
	// not a cosmetic loss.
	pipe.storeTraceWithArtifacts(context.Background(), tr, "s1", "turn-1", "api", nil)

	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM pipeline_traces WHERE turn_id = ?`, "turn-1").Scan(&n); err != nil {
		t.Fatalf("count pipeline_traces: %v", err)
	}
	if n != 1 {
		t.Errorf("pipeline_traces holds %d row(s) for the turn, want 1: the trace was dropped and no RCA can see this turn's stages", n)
	}
}

func TestStoreTraceWithArtifacts_PersistsAuthoritativeTurnID(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := &Pipeline{store: store}
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("test")
	tr.EndSpan("ok")

	pipe.storeTraceWithArtifacts(context.Background(), tr, "s1", "turn-123", "api", nil)

	var got string
	if err := store.QueryRowContext(context.Background(), `SELECT turn_id FROM pipeline_traces ORDER BY created_at DESC LIMIT 1`).Scan(&got); err != nil {
		t.Fatalf("select pipeline trace turn_id: %v", err)
	}
	if got != "turn-123" {
		t.Fatalf("pipeline_traces.turn_id = %q, want %q", got, "turn-123")
	}
}

func TestStoreTraceWithArtifacts_PersistsWhenCallerContextCanceled(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := &Pipeline{store: store}
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("test")
	tr.EndSpan("ok")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	pipe.storeTraceWithArtifacts(ctx, tr, "s1", "turn-canceled", "api", nil)

	var got string
	if err := store.QueryRowContext(context.Background(), `SELECT turn_id FROM pipeline_traces ORDER BY created_at DESC LIMIT 1`).Scan(&got); err != nil {
		t.Fatalf("select pipeline trace turn_id: %v", err)
	}
	if got != "turn-canceled" {
		t.Fatalf("pipeline_traces.turn_id = %q, want %q", got, "turn-canceled")
	}
}

// ---------------------------------------------------------------------------
// pipeline_stages.go — prepareStreamInference
// ---------------------------------------------------------------------------

func TestPrepareStreamInference_WithStreamer(t *testing.T) {
	pipe := &Pipeline{
		streamer: &testStreamPreparer{},
	}
	sess := NewSession("s1", "a1", "Bot")
	outcome, err := pipe.prepareStreamInference(context.Background(), Config{}, sess, "m1")
	if err != nil {
		t.Fatalf("prepareStreamInference: %v", err)
	}
	if !outcome.Stream {
		t.Error("should be a stream outcome")
	}
	if outcome.StreamRequest == nil {
		t.Error("StreamRequest should be set")
	}
}

func TestPrepareStreamInference_NoStreamer(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")
	outcome, err := pipe.prepareStreamInference(context.Background(), Config{}, sess, "m1")
	if err != nil {
		t.Fatalf("prepareStreamInference: %v", err)
	}
	if !outcome.Stream {
		t.Error("should be a stream outcome")
	}
	if outcome.StreamRequest != nil {
		t.Error("StreamRequest should be nil without streamer")
	}
}

type testStreamPreparer struct{}

func (s *testStreamPreparer) PrepareStream(_ context.Context, _ *Session) (*llm.Request, error) {
	return &llm.Request{Stream: true}, nil
}

func TestPrepareStreamInference_StreamerError(t *testing.T) {
	pipe := &Pipeline{
		streamer: &errorStreamPreparer{},
	}
	sess := NewSession("s1", "a1", "Bot")
	_, err := pipe.prepareStreamInference(context.Background(), Config{}, sess, "m1")
	if err == nil {
		t.Error("should return error when streamer fails")
	}
}

type errorStreamPreparer struct{}

func (s *errorStreamPreparer) PrepareStream(_ context.Context, _ *Session) (*llm.Request, error) {
	return nil, errors.New("stream prep failed")
}

// ---------------------------------------------------------------------------
// pipeline_stages.go — runStandardInference edge cases
// ---------------------------------------------------------------------------

func TestRunStandardInference_NoExecutor(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")
	_, err := pipe.runStandardInference(context.Background(), Config{}, sess, "m1", "t1")
	if err == nil {
		t.Error("should fail without executor")
	}
}

func TestRunStandardInference_WithGuards(t *testing.T) {
	store := testutil.TempStore(t)
	bgw := core.NewBackgroundWorker(4)
	pipe := &Pipeline{
		store:    store,
		executor: &stubExec{response: "test response"},
		guards:   guards.NewSource(guards.DefaultGuardChain()),
		bgWorker: bgw,
	}
	sess := NewSession("s1", "a1", "Bot")
	outcome, err := pipe.runStandardInference(context.Background(), Config{GuardSet: guards.GuardSetFull}, sess, "m1", "t1")
	if err != nil {
		t.Fatalf("runStandardInference: %v", err)
	}
	if outcome.Content == "" {
		t.Error("should produce content")
	}
}

type stubExec struct {
	response string
}

func (s *stubExec) RunLoop(_ context.Context, sess *Session) (string, int, error) {
	sess.AddAssistantMessage(s.response, nil)
	return s.response, 1, nil
}

type errorExec struct{}

func (e *errorExec) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	return "", 0, errors.New("inference exploded")
}

func TestRunStandardInference_ExecutorError(t *testing.T) {
	store := testutil.TempStore(t)
	bgw := core.NewBackgroundWorker(4)
	pipe := &Pipeline{
		store:    store,
		executor: &errorExec{},
		bgWorker: bgw,
	}
	sess := NewSession("s1", "a1", "Bot")
	_, err := pipe.runStandardInference(context.Background(), Config{}, sess, "m1", "t1")
	if err == nil {
		t.Error("should propagate executor error")
	}
}

// ---------------------------------------------------------------------------
// bot_commands.go — cmdMemory, cmdMemoryStats, cmdMemorySearch
// ---------------------------------------------------------------------------

func TestCmdMemory_NoArgs(t *testing.T) {
	h := NewBotCommandHandler(nil, nil)
	sess := NewSession("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "", sess)
	if result == nil || result.Content == "" {
		t.Error("empty args should return usage help")
	}
}

func TestCmdMemory_NoStore(t *testing.T) {
	h := NewBotCommandHandler(nil, nil) // no store
	sess := NewSession("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "stats", sess)
	if result == nil {
		t.Fatal("should return result")
	}
	if result.Content == "" {
		t.Error("should say memory unavailable")
	}
}

func TestCmdMemory_UnknownSubcommand(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "foobar", sess)
	if result == nil {
		t.Fatal("should return result")
	}
}

func TestCmdMemory_SearchNoQuery(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "search", sess)
	if result == nil {
		t.Fatal("should return usage")
	}
}

func TestCmdMemory_SearchEmpty(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "search   ", sess)
	if result == nil {
		t.Fatal("should return usage for empty query")
	}
}

func TestCmdMemoryStats(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")
	result, err := h.cmdMemoryStats(context.Background(), sess)
	if err != nil {
		t.Fatalf("cmdMemoryStats: %v", err)
	}
	if result == nil || result.Content == "" {
		t.Error("should return stats")
	}
}

func TestCmdMemorySearch(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")

	// Insert some test data.
	_, _ = store.ExecContext(context.Background(),
		`INSERT INTO episodic_memory (id, agent_id, content, embedding, event_type)
		 VALUES (?, ?, ?, zeroblob(16), 'test')`,
		db.NewID(), "a1", "Hello world test data for search")

	result, err := h.cmdMemorySearch(context.Background(), "test", sess)
	if err != nil {
		t.Fatalf("cmdMemorySearch: %v", err)
	}
	if result == nil || result.Content == "" {
		t.Error("should return search results")
	}
}

func TestCmdMemorySearch_NoResults(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")
	result, err := h.cmdMemorySearch(context.Background(), "xyznonexistent", sess)
	if err != nil {
		t.Fatalf("cmdMemorySearch: %v", err)
	}
	if result == nil {
		t.Fatal("should return result even with no matches")
	}
}

// Test the /memory command through TryHandle to cover the full dispatch path.
func TestBotCommand_MemoryStats_ViaTryHandle(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")
	result, ok := h.TryHandle(context.Background(), "/memory stats", sess)
	if !ok {
		t.Error("should match /memory command")
	}
	if result == nil || result.Content == "" {
		t.Error("should return memory stats")
	}
}

func TestBotCommand_MemorySearch_ViaTryHandle(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := NewSession("s1", "a1", "Bot")
	result, ok := h.TryHandle(context.Background(), "/memory search hello", sess)
	if !ok {
		t.Error("should match /memory command")
	}
	if result == nil || result.Content == "" {
		t.Error("should return search results")
	}
}
