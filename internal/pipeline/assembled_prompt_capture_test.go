// Rule-14 instrumentation coverage for the assembled-prompt capture: the exact
// messages array sent to the LLM is persisted (bounded) per turn so a stale-line
// "history bleed" (e.g. a stale leaseback line carried in via raw history vs recall)
// can be byte-proven from recorded state after the fact. Pre-capture, only an INT
// message COUNT (request_messages) and an approx-token NUMBER were persisted —
// neither recorded the actual bytes, so the bleed was undiagnosable.
package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/llm"
	"roboticus/testutil"
)

// TestCaptureAssembledPrompt_PersistsOrderedRolesAndDistinctiveLine builds a
// known multi-message assembled prompt (including a distinctive stale-topic
// line), records the capture into the recorder, flushes via the existing
// storeTurnDiagnostics per-turn write, reads it back, and asserts the distinctive
// line and the ordered roles survive in recorded state.
func TestCaptureAssembledPrompt_PersistsOrderedRolesAndDistinctiveLine(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	dr := NewTurnDiagnosticsRecorder("sess-bleed", "turn-bleed", "api")

	const distinctive = "The depot is transferring to Northgate under a leaseback arrangement."
	msgs := []llm.Message{
		{Role: "system", Content: "You are a helpful assistant."},
		{Role: "user", Content: "What did we decide last time?"},
		{Role: "assistant", Content: distinctive},
		{Role: "user", Content: "Summarize the current request."},
	}

	dr.SetSummaryField("request_messages_json", captureAssembledPrompt(msgs))
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var captured string
	if err := store.QueryRowContext(context.Background(),
		`SELECT request_messages_json FROM turn_diagnostics WHERE turn_id = ?`, "turn-bleed",
	).Scan(&captured); err != nil {
		t.Fatalf("read request_messages_json: %v", err)
	}
	if strings.TrimSpace(captured) == "" {
		t.Fatalf("request_messages_json was empty: the assembled prompt was NOT persisted")
	}

	var cap capturedPrompt
	if err := json.Unmarshal([]byte(captured), &cap); err != nil {
		t.Fatalf("decode captured prompt: %v (raw=%q)", err, captured)
	}

	if len(cap.Messages) != len(msgs) {
		t.Fatalf("captured %d messages, want %d", len(cap.Messages), len(msgs))
	}
	wantRoles := []string{"system", "user", "assistant", "user"}
	for i, want := range wantRoles {
		if cap.Messages[i].Role != want {
			t.Fatalf("message[%d] role = %q, want %q (ordering lost)", i, cap.Messages[i].Role, want)
		}
	}
	if !strings.Contains(cap.Messages[2].Content, "Northgate") || !strings.Contains(cap.Messages[2].Content, "leaseback") {
		t.Fatalf("distinctive stale-topic line not persisted in assembled prompt: %q", cap.Messages[2].Content)
	}
	if cap.Messages[2].Truncated {
		t.Fatalf("short distinctive line was marked truncated unexpectedly")
	}
}

// TestCaptureAssembledPrompt_PreservesContextKindForBleedRCA locks the Rule-14
// instrumentation that makes a history-bleed RCA possible: each captured message
// carries its ContextKind, so a reader can tell whether a stale line entered via
// raw history (history) vs an off-topic summary (topic_summary) vs recall
// (memory) — role alone is ambiguous. A refactor that drops the field would
// re-blind this RCA, exactly the gap that kept the monolith bleed undiagnosable.
func TestCaptureAssembledPrompt_PreservesContextKindForBleedRCA(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "preamble", ContextKind: llm.ContextKindSystem},
		{Role: "system", Content: "[earlier topic summary]", ContextKind: llm.ContextKindTopicSummary},
		{Role: "user", Content: "stale leaseback line", ContextKind: llm.ContextKindHistory},
		{Role: "user", Content: "current request", ContextKind: llm.ContextKindCurrentUser},
	}

	var cap capturedPrompt
	if err := json.Unmarshal([]byte(captureAssembledPrompt(msgs)), &cap); err != nil {
		t.Fatalf("decode captured prompt: %v", err)
	}
	if len(cap.Messages) != len(msgs) {
		t.Fatalf("captured %d messages, want %d", len(cap.Messages), len(msgs))
	}
	wantKinds := []string{
		llm.ContextKindSystem, llm.ContextKindTopicSummary,
		llm.ContextKindHistory, llm.ContextKindCurrentUser,
	}
	for i, want := range wantKinds {
		if cap.Messages[i].ContextKind != want {
			t.Fatalf("message[%d] context_kind = %q, want %q (bleed RCA re-blinded)", i, cap.Messages[i].ContextKind, want)
		}
	}
}

// TestCaptureAssembledPrompt_BoundsOversizedContentAndMarksTruncated asserts that
// an oversized message is clipped to the per-message cap, marked truncated with a
// total-bytes marker, and that the whole capture is bounded by the per-turn cap
// (never stored unbounded).
func TestCaptureAssembledPrompt_BoundsOversizedContentAndMarksTruncated(t *testing.T) {
	huge := strings.Repeat("x", maxCapturedMessageBytes*4)
	msgs := []llm.Message{
		{Role: "user", Content: huge},
	}

	raw := captureAssembledPrompt(msgs)
	if len(raw) > maxCapturedPromptBytes*2 {
		// The serialized JSON has per-message/structural overhead, but it must be
		// bounded near the cap, not proportional to the 4x-oversized input.
		t.Fatalf("captured prompt JSON is not bounded: len=%d (per-turn cap=%d)", len(raw), maxCapturedPromptBytes)
	}

	var cap capturedPrompt
	if err := json.Unmarshal([]byte(raw), &cap); err != nil {
		t.Fatalf("decode captured prompt: %v", err)
	}
	if len(cap.Messages) != 1 {
		t.Fatalf("captured %d messages, want 1", len(cap.Messages))
	}
	m := cap.Messages[0]
	if !m.Truncated {
		t.Fatalf("oversized message was not marked truncated")
	}
	if len(m.Content) > maxCapturedMessageBytes {
		t.Fatalf("message content not clipped to cap: len=%d, cap=%d", len(m.Content), maxCapturedMessageBytes)
	}
	if m.TotalBytes < len(huge) {
		t.Fatalf("total-bytes marker = %d, want >= original %d (self-describing capture lost)", m.TotalBytes, len(huge))
	}
}

// TestCaptureAssembledPrompt_BoundsTotalCapturedBytesAcrossManyMessages asserts the
// whole-turn cap holds even when each message is individually small but there are
// many of them (so the capture is marked clipped and stops, not unbounded).
func TestCaptureAssembledPrompt_BoundsTotalCapturedBytesAcrossManyMessages(t *testing.T) {
	var msgs []llm.Message
	body := strings.Repeat("y", 1024)
	for i := 0; i < 200; i++ { // ~200KB raw, far over the per-turn cap
		msgs = append(msgs, llm.Message{Role: "user", Content: body})
	}

	raw := captureAssembledPrompt(msgs)
	var cap capturedPrompt
	if err := json.Unmarshal([]byte(raw), &cap); err != nil {
		t.Fatalf("decode captured prompt: %v", err)
	}
	if !cap.Clipped {
		t.Fatalf("expected the capture to be marked clipped when total exceeds the per-turn cap")
	}
	if len(cap.Messages) >= len(msgs) {
		t.Fatalf("expected fewer captured messages than the %d supplied (per-turn cap not enforced); got %d", len(msgs), len(cap.Messages))
	}
	if cap.TotalMessages != len(msgs) {
		t.Fatalf("total-messages marker = %d, want %d (reader cannot tell how many were dropped)", cap.TotalMessages, len(msgs))
	}
}

// TestPipelineRun_PersistsRequestMessagesJSONAlongsideCountAndTokens is the
// no-regression + end-to-end assertion: a real standard-inference turn must
// continue to populate the request_messages COUNT and request_approx_tokens
// NUMBER, AND now also populate the new request_messages_json capture via the
// SAME existing per-turn diagnostics write (no new lock/long write).
func TestPipelineRun_PersistsRequestMessagesJSONAlongsideCountAndTokens(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"Here is a concise response.",
	}}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	cfg.GuardSet = GuardSetNone

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Why do Go closures capture variables?",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	var requestMessages, requestApproxTokens int
	var requestMessagesJSON string
	if err := store.QueryRowContext(context.Background(),
		`SELECT request_messages, request_approx_tokens, COALESCE(request_messages_json, '')
		   FROM turn_diagnostics WHERE turn_id = ?`,
		outcome.TurnID,
	).Scan(&requestMessages, &requestApproxTokens, &requestMessagesJSON); err != nil {
		t.Fatalf("read turn_diagnostics request fields: %v", err)
	}

	// No regression: the count and approx tokens still populate.
	if requestMessages <= 0 {
		t.Fatalf("request_messages = %d, want > 0 (count regressed)", requestMessages)
	}
	if requestApproxTokens <= 0 {
		t.Fatalf("request_approx_tokens = %d, want > 0 (approx tokens regressed)", requestApproxTokens)
	}

	// New capture: the assembled prompt bytes are persisted via the same write.
	if strings.TrimSpace(requestMessagesJSON) == "" {
		t.Fatalf("request_messages_json is empty: assembled prompt not captured on a real turn")
	}
	var cap capturedPrompt
	if err := json.Unmarshal([]byte(requestMessagesJSON), &cap); err != nil {
		t.Fatalf("decode request_messages_json: %v (raw=%q)", err, requestMessagesJSON)
	}
	if len(cap.Messages) == 0 {
		t.Fatalf("captured prompt has no messages")
	}
	// The capture must record the count consistently with the COUNT column so an
	// RCA reader can correlate the bytes against the cardinal.
	if cap.TotalMessages != requestMessages {
		t.Fatalf("captured TotalMessages = %d, request_messages column = %d (inconsistent)", cap.TotalMessages, requestMessages)
	}
}

// The capture must record the tool-call PAIRING, because that is what a malformed request is made
// of and this capture is the only record of what was assembled.
//
// RECORDED (release soak 2026-08-15). A provider rejected an assembled request outright:
// "an assistant message with 'tool_calls' must be followed by tool messages responding to each
// 'tool_call_id'. The following tool_call_ids did not have response messages: request_tools:5".
// The capture stored role and content only, so the malformed pairing -- the entire substance of the
// failure -- was absent from recorded state. The RCA could establish THAT the request was malformed
// only because the provider happened to name the id in its error, and could not establish WHICH
// assembly step broke it. The next occurrence must be diagnosable from the trail alone.
func TestCaptureAssembledPrompt_RecordsToolCallPairing(t *testing.T) {
	msgs := []llm.Message{
		{Role: "assistant", Content: "working", ToolCalls: []llm.ToolCall{{ID: "request_tools:5"}}},
		{Role: "tool", ToolCallID: "request_tools:5", Content: "loaded"},
	}

	got := captureAssembledPrompt(msgs)

	for _, want := range []string{`"tool_call_ids":["request_tools:5"]`, `"tool_call_id":"request_tools:5"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("capture cannot show the pairing (missing %s): %s", want, got)
		}
	}
}

// An ORPHANED call is exactly the shape the provider rejects, and it must be visible as such in the
// trail: the call id present with no answering message carrying it.
func TestCaptureAssembledPrompt_ShowsAnOrphanedToolCall(t *testing.T) {
	msgs := []llm.Message{
		{Role: "assistant", Content: "working", ToolCalls: []llm.ToolCall{{ID: "write_file:20"}}},
		{Role: "user", Content: "next question"},
	}

	got := captureAssembledPrompt(msgs)

	if !strings.Contains(got, `"tool_call_ids":["write_file:20"]`) {
		t.Fatalf("the requesting call is not recorded: %s", got)
	}
	if strings.Contains(got, `"tool_call_id":"write_file:20"`) {
		t.Fatalf("no message answered this call, so no tool_call_id should appear: %s", got)
	}
}
