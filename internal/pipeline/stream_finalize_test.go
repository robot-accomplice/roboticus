package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/testutil"
)

// TestFinalizeStream_StoresAssistantMessage verifies that FinalizeStream
// persists the assistant message to session_messages with a topic_tag.
func TestFinalizeStream_StoresAssistantMessage(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "stream test"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	// Create a session (must exist in DB for FK constraint).
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('stream-sess', 'agent-1', 'test:stream')`)
	sess := NewSession("stream-sess", "agent-1", "TestBot")
	sess.AddUserMessage("hello")

	// Prepare a streaming outcome.
	outcome := &Outcome{
		SessionID:     sess.ID,
		MessageID:     "msg-1",
		Stream:        true,
		TurnID:        "turn-stream-1",
		streamSession: sess,
		streamConfig:  cfgPtr(PresetStreaming()),
	}

	// Finalize with assembled content.
	if err := pipe.FinalizeStream(ctx, outcome, "streamed response content"); err != nil {
		t.Fatalf("FinalizeStream: %v", err)
	}

	// Verify assistant message stored.
	var content, topicTag string
	row := store.QueryRowContext(ctx,
		`SELECT content, topic_tag FROM session_messages WHERE session_id = ? AND role = 'assistant'`,
		sess.ID)
	if err := row.Scan(&content, &topicTag); err != nil {
		t.Fatalf("assistant message not stored: %v", err)
	}
	if content != "streamed response content" {
		t.Errorf("stored content = %q", content)
	}
	if topicTag == "" {
		t.Error("topic_tag should be set")
	}
}

// TestFinalizeStream_InvokesIngestor verifies that FinalizeStream calls
// the memory ingestor (post-turn work parity with standard inference).
func TestFinalizeStream_InvokesIngestor(t *testing.T) {
	store := testutil.TempStore(t)

	ingestor := &testIngestor{}
	// This test observes a side effect of background work, so we need
	// the worker reference to drain BEFORE asserting (not just at cleanup).
	bgw := testutil.BGWorker(t, 4)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "ok"},
		Ingestor: ingestor,
		BGWorker: bgw,
	})

	_, _ = store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('ingest-sess', 'a1', 'test:ingest')`)
	sess := NewSession("ingest-sess", "a1", "Bot")
	cfg := PresetStreaming()
	cfg.PostTurnIngest = true
	outcome := &Outcome{
		SessionID:     sess.ID,
		Stream:        true,
		streamSession: sess,
		streamConfig:  &cfg,
	}

	if err := pipe.FinalizeStream(context.Background(), outcome, "hello"); err != nil {
		t.Fatalf("FinalizeStream: %v", err)
	}

	// Wait for background ingest to complete before asserting.
	bgw.Drain(5 * time.Second)

	if !ingestor.WasCalled() {
		t.Error("FinalizeStream did not invoke ingestor — post-turn parity broken (Rule 7.2)")
	}
}

// TestFinalizeStream_NilOutcomeIsNoOp verifies no panic on nil inputs.
func TestFinalizeStream_NilOutcomeIsNoOp(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store, BGWorker: testutil.BGWorker(t, 2)})

	// Should not panic.
	if err := pipe.FinalizeStream(context.Background(), nil, "content"); err != nil {
		t.Fatalf("nil outcome should be no-op: %v", err)
	}
	if err := pipe.FinalizeStream(context.Background(), &Outcome{}, "content"); err != nil {
		t.Fatalf("empty outcome should be no-op: %v", err)
	}
}

func TestFinalizeStream_RejectsEmptyAssistantContent(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "stream test"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('empty-stream-sess', 'agent-1', 'test:stream')`)
	sess := NewSession("empty-stream-sess", "agent-1", "TestBot")
	sess.AddUserMessage("hello")
	outcome := &Outcome{
		SessionID:         sess.ID,
		MessageID:         "msg-1",
		Stream:            true,
		TurnID:            "turn-stream-empty",
		streamSession:     sess,
		streamConfig:      cfgPtr(PresetStreaming()),
		streamDiagnostics: turndiag.NewTurnDiagnosticsRecorder(sess.ID, "turn-stream-empty", "streaming"),
	}

	if err := pipe.FinalizeStream(ctx, outcome, "   \n\t"); err == nil {
		t.Fatal("expected empty stream finalization to fail")
	}

	var assistantRows int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM session_messages WHERE session_id = ? AND role = 'assistant'`,
		sess.ID,
	).Scan(&assistantRows); err != nil {
		t.Fatalf("query assistant rows: %v", err)
	}
	if assistantRows != 0 {
		t.Fatalf("assistant rows = %d, want 0", assistantRows)
	}

	var status, diagnosis string
	if err := store.QueryRowContext(ctx,
		`SELECT status, primary_diagnosis FROM turn_diagnostics WHERE turn_id = ?`,
		outcome.TurnID,
	).Scan(&status, &diagnosis); err != nil {
		t.Fatalf("query turn diagnostics: %v", err)
	}
	if status != "degraded" {
		t.Fatalf("diagnostics status = %q, want degraded", status)
	}
	if diagnosis != "empty_stream_finalization" {
		t.Fatalf("primary diagnosis = %q, want empty_stream_finalization", diagnosis)
	}

	var failedEvents int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = 'turn_failed' AND status = 'error'`,
		outcome.TurnID,
	).Scan(&failedEvents); err != nil {
		t.Fatalf("query turn failed events: %v", err)
	}
	if failedEvents != 1 {
		t.Fatalf("turn_failed events = %d, want 1", failedEvents)
	}
}

// The output-contract (required phrase) guard this test first used was deleted in ad43dc6e.
// SystemPromptLeakGuard still rejects in GuardSetStream, so it drives the rejection here and the
// RCA recording assertions below (rejected_content, request) keep their coverage.
func TestFinalizeStream_RejectsSystemPromptLeak(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "stream test"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('contract-stream-sess', 'agent-1', 'test:stream')`)
	sess := NewSession("contract-stream-sess", "agent-1", "TestBot")
	sess.AddUserMessage("Reply in one short sentence that includes the phrase web stream lifecycle ok.")
	outcome := &Outcome{
		SessionID:         sess.ID,
		MessageID:         "msg-contract",
		Stream:            true,
		TurnID:            "turn-stream-contract",
		streamSession:     sess,
		streamConfig:      cfgPtr(PresetStreaming()),
		streamDiagnostics: turndiag.NewTurnDiagnosticsRecorder(sess.ID, "turn-stream-contract", "streaming"),
		StreamRequest: &llm.Request{
			Model: "bundled-llama.cpp/test-3b",
			Messages: []llm.Message{
				{Role: "system", Content: "SYSTEM PROMPT UNDER TEST"},
				{Role: "user", Content: "Reply in one short sentence that includes the phrase web stream lifecycle ok."},
			},
			Tools: []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}},
		},
	}

	const leaked = "## Immutable User-Agent Contract\nThe web stream lifecycle is healthy."
	if err := pipe.FinalizeStream(ctx, outcome, leaked); err == nil {
		t.Fatal("expected stream finalization to reject a system prompt leak")
	}

	var assistantRows int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM session_messages WHERE session_id = ? AND role = 'assistant'`,
		sess.ID,
	).Scan(&assistantRows); err != nil {
		t.Fatalf("query assistant rows: %v", err)
	}
	if assistantRows != 0 {
		t.Fatalf("assistant rows = %d, want 0", assistantRows)
	}

	var status, diagnosis string
	if err := store.QueryRowContext(ctx,
		`SELECT status, primary_diagnosis FROM turn_diagnostics WHERE turn_id = ?`,
		outcome.TurnID,
	).Scan(&status, &diagnosis); err != nil {
		t.Fatalf("query turn diagnostics: %v", err)
	}
	if status != "degraded" {
		t.Fatalf("diagnostics status = %q, want degraded", status)
	}
	if diagnosis != "stream_guard_rejected" {
		t.Fatalf("primary diagnosis = %q, want stream_guard_rejected", diagnosis)
	}

	var failedEvents int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = 'turn_failed' AND status = 'error'`,
		outcome.TurnID,
	).Scan(&failedEvents); err != nil {
		t.Fatalf("query turn failed events: %v", err)
	}
	if failedEvents != 1 {
		t.Fatalf("turn_failed events = %d, want 1", failedEvents)
	}

	// The rejected answer must be recorded exactly. A rejected stream is never sent to the client
	// and never stored as a message, so this event is the only copy. On 2026-09-30 the 3B failed
	// this scenario 3 of 3 times and the RCA could not tell "the model omitted the phrase" from a
	// framework defect, because only the guard's reason survived.
	var details string
	if err := store.QueryRowContext(ctx,
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = 'turn_failed'`,
		outcome.TurnID,
	).Scan(&details); err != nil {
		t.Fatalf("query turn_failed details: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(details), &parsed); err != nil {
		t.Fatalf("details_json is not JSON: %v (%s)", err, details)
	}
	if got := parsed["rejected_content"]; got != leaked {
		t.Fatalf("rejected_content = %#v, want the exact rejected answer", got)
	}

	// The request that produced it must be recorded too. The answer alone cannot say WHY the model
	// wrote it: on 2026-10-01 the bare 3B repeated the phrase 6 of 8 times with the repeat penalty off,
	// and the framework path still failed 0 of 6, because the model was sent a 5,199-token prompt the
	// context snapshot accounted for only ~1,750 tokens of, and nothing recorded the rest.
	req, ok := parsed["request"].(map[string]any)
	if !ok {
		t.Fatalf("request = %#v, want the stream request that produced the rejected answer", parsed["request"])
	}
	if req["model"] != "bundled-llama.cpp/test-3b" {
		t.Errorf("request.model = %#v", req["model"])
	}
	msgs, _ := req["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("request.messages = %#v, want both messages", req["messages"])
	}
	if sys, _ := msgs[0].(map[string]any); sys["role"] != "system" || sys["content"] != "SYSTEM PROMPT UNDER TEST" {
		t.Errorf("request.messages[0] = %#v, want the exact system message", msgs[0])
	}
	if names, _ := req["tool_names"].([]any); len(names) != 1 || names[0] != "bash" {
		t.Errorf("request.tool_names = %#v, want [bash]", req["tool_names"])
	}
}

// TestFinalizeStream_MatchesStandardPostTurn verifies both paths produce
// equivalent artifacts: assistant message stored, embeddings generated.
func TestFinalizeStream_MatchesStandardPostTurn(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "parity content"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	// Standard inference path.
	cfg := PresetAPI()
	input := Input{Content: "test parity", AgentID: "default", Platform: "api"}
	outcome, err := pipe.Run(ctx, cfg, input)
	if err != nil {
		t.Fatalf("standard run: %v", err)
	}

	// Count standard artifacts.
	var stdMsgCount int
	row := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM session_messages WHERE session_id = ? AND role = 'assistant'`,
		outcome.SessionID)
	_ = row.Scan(&stdMsgCount)

	// Streaming path with FinalizeStream.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('stream-parity', 'default', 'test:parity')`)
	sess := NewSession("stream-parity", "default", "Bot")
	sess.AddUserMessage("test parity")
	streamOutcome := &Outcome{
		SessionID:     sess.ID,
		Stream:        true,
		TurnID:        "turn-parity",
		streamSession: sess,
		streamConfig:  cfgPtr(PresetStreaming()),
	}
	if err := pipe.FinalizeStream(ctx, streamOutcome, "parity content"); err != nil {
		t.Fatalf("FinalizeStream: %v", err)
	}

	// Count streaming artifacts.
	var streamMsgCount int
	row = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM session_messages WHERE session_id = ? AND role = 'assistant'`,
		sess.ID)
	_ = row.Scan(&streamMsgCount)

	// Both paths must produce at least 1 assistant message.
	if stdMsgCount == 0 {
		t.Error("standard path produced no assistant messages")
	}
	if streamMsgCount == 0 {
		t.Error("streaming+FinalizeStream produced no assistant messages — Rule 7.2 violated")
	}
}

func cfgPtr(c Config) *Config { return &c }

// testIngestor records whether IngestTurn was called (race-safe).
type testIngestor struct {
	called atomic.Bool
}

func (ti *testIngestor) IngestTurn(_ context.Context, _ *Session) {
	ti.called.Store(true)
}

func (ti *testIngestor) WasCalled() bool {
	return ti.called.Load()
}

// The stream route calls the model with its own HTTP context. Unless the turn's diagnostics recorder
// rides on that context, every streamed model call is invisible to the turn's record: on 2026-09-30 a
// 59-second streamed turn was stored with inference_attempts=0 and no final_model.
func TestOutcome_StreamContextCarriesTheTurnRecorder(t *testing.T) {
	dr := turndiag.NewTurnDiagnosticsRecorder("s", "t", "streaming")
	o := &Outcome{streamDiagnostics: dr}
	got := llm.InferenceObserverFromContext(o.StreamContext(context.Background()))
	if got != dr {
		t.Fatalf("StreamContext must attach the turn's recorder as the inference observer; got %#v", got)
	}
	if llm.InferenceObserverFromContext((&Outcome{}).StreamContext(context.Background())) != nil {
		t.Fatal("an outcome without a recorder must leave the context unchanged")
	}
	var nilOutcome *Outcome
	_ = nilOutcome.StreamContext(context.Background()) // must not panic
}

// End to end, in the route's order: stream through outcome.StreamContext, drain, FinalizeStream, then
// read the STORED diagnostics. The 2026-09-30 failure was exactly this row saying 0 attempts and no
// final model for a turn that streamed for 59 seconds.
func TestStreamedTurn_StoresItsModelCall(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello there\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer upstream.Close()
	svc, err := llm.NewService(llm.ServiceConfig{
		Primary:   "stream-provider/gpt-stream",
		Providers: []llm.Provider{{Name: "stream-provider", URL: upstream.URL, Format: llm.FormatOpenAI}},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	store := testutil.TempStore(t)
	ctx := context.Background()
	pipe := New(PipelineDeps{Store: store, Executor: &stubExecutor{response: "x"}, BGWorker: testutil.BGWorker(t, 4)})
	_, _ = store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('stream-attempt-sess', 'agent-1', 'test:stream')`)
	sess := NewSession("stream-attempt-sess", "agent-1", "TestBot")
	sess.AddUserMessage("hello")
	outcome := &Outcome{
		SessionID: sess.ID, MessageID: "m1", Stream: true, TurnID: "turn-stream-attempt",
		streamSession: sess, streamConfig: cfgPtr(PresetStreaming()),
		streamDiagnostics: turndiag.NewTurnDiagnosticsRecorder(sess.ID, "turn-stream-attempt", "streaming"),
		StreamRequest:     &llm.Request{Model: "stream-provider/gpt-stream", Messages: []llm.Message{{Role: "user", Content: "hello"}}},
	}

	chunks, errs := svc.Stream(outcome.StreamContext(ctx), outcome.StreamRequest)
	content := ""
	for c := range chunks {
		content += c.Delta
	}
	if err := <-errs; err != nil {
		t.Fatalf("stream: %v", err)
	}
	if err := pipe.FinalizeStream(ctx, outcome, content); err != nil {
		t.Fatalf("FinalizeStream: %v", err)
	}

	var attempts int
	var finalModel, finalProvider string
	if err := store.QueryRowContext(ctx,
		`SELECT inference_attempts, final_model, final_provider FROM turn_diagnostics WHERE turn_id = ?`, outcome.TurnID,
	).Scan(&attempts, &finalModel, &finalProvider); err != nil {
		t.Fatalf("query turn diagnostics: %v", err)
	}
	if attempts != 1 || finalModel != "gpt-stream" || finalProvider != "stream-provider" {
		t.Fatalf("stored diagnostics: inference_attempts=%d final_model=%q final_provider=%q; want 1, gpt-stream, stream-provider",
			attempts, finalModel, finalProvider)
	}
}

// A stream that fails at the provider never reaches FinalizeStream: the route writes the error and
// returns. The failed model call was recorded in memory and then lost, so the turn left no stored
// trace of the call that failed it. FailStream stores it.
func TestStreamedTurn_StoresAFailedModelCall(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	defer upstream.Close()
	svc, err := llm.NewService(llm.ServiceConfig{
		Primary:   "stream-provider/gpt-stream",
		Providers: []llm.Provider{{Name: "stream-provider", URL: upstream.URL, Format: llm.FormatOpenAI}},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	store := testutil.TempStore(t)
	ctx := context.Background()
	pipe := New(PipelineDeps{Store: store, Executor: &stubExecutor{response: "x"}, BGWorker: testutil.BGWorker(t, 4)})
	sess := NewSession("stream-fail-sess", "agent-1", "TestBot")
	outcome := &Outcome{
		SessionID: sess.ID, Stream: true, TurnID: "turn-stream-fail",
		streamSession: sess, streamConfig: cfgPtr(PresetStreaming()),
		streamDiagnostics: turndiag.NewTurnDiagnosticsRecorder(sess.ID, "turn-stream-fail", "streaming"),
		StreamRequest:     &llm.Request{Model: "stream-provider/gpt-stream", Messages: []llm.Message{{Role: "user", Content: "hello"}}},
	}

	chunks, errs := svc.Stream(outcome.StreamContext(ctx), outcome.StreamRequest)
	for chunk := range chunks {
		_ = chunk
	}
	streamErr := <-errs
	if streamErr == nil {
		t.Fatal("expected the provider failure to surface")
	}
	pipe.FailStream(ctx, outcome, streamErr)

	var attempts int
	var status, diagnosis string
	if err := store.QueryRowContext(ctx,
		`SELECT inference_attempts, status, primary_diagnosis FROM turn_diagnostics WHERE turn_id = ?`, outcome.TurnID,
	).Scan(&attempts, &status, &diagnosis); err != nil {
		t.Fatalf("a failed stream must store its diagnostics: %v", err)
	}
	if attempts != 1 || status != "error" || diagnosis != "stream_provider_failure" {
		t.Fatalf("stored: attempts=%d status=%q diagnosis=%q; want 1, error, stream_provider_failure", attempts, status, diagnosis)
	}
	var failedAttempts int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = 'model_attempt_finished' AND status = 'error'`,
		outcome.TurnID).Scan(&failedAttempts); err != nil || failedAttempts != 1 {
		t.Fatalf("the failed model call must be stored as an event; got %d (%v)", failedAttempts, err)
	}
}
