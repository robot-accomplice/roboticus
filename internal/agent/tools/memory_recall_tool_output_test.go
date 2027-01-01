package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
)

// The context builder stubs an oversized tool result out of the request and tells the model to
// fetch it with recall_memory(tool_call_id). If that handle does not resolve, the stub is a
// promise the framework cannot keep: the model is told the output still exists, asks for it, is
// refused, and its only remaining move is to run the tool again — repeating whatever side effect
// it had. These tests hold the handle end to end.
func seedToolCall(t *testing.T, store *db.Store, sessionID, turnID, callID, name, output, status string) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT OR IGNORE INTO sessions (id, agent_id, created_at) VALUES (?, 'agent', datetime('now'))`, sessionID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT OR IGNORE INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, turnID, sessionID); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	if err := db.NewToolsRepository(store).Record(ctx, db.ToolCallRow{
		ID:       turnID + ":" + callID,
		TurnID:   turnID,
		ToolName: name,
		Input:    "{}",
		Output:   output,
		Status:   status,
	}); err != nil {
		t.Fatalf("seed tool call: %v", err)
	}
}

func TestRecallMemory_FetchesTrimmedToolOutputByCallID(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "recall.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	const payload = "GENEVA 18C partly cloudy; no departure delays reported"
	seedToolCall(t, store, "sess-1", "turn-1", "call-7", "http_fetch", payload, "success")

	tool := NewMemoryRecallTool(store)
	res, err := tool.Execute(context.Background(), `{"tool_call_id":"call-7"}`, &Context{SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res.Output, payload) {
		t.Fatalf("recall did not return the stored output; got: %q", res.Output)
	}
	if !strings.Contains(res.Output, "http_fetch") {
		t.Errorf("recall did not name the tool that produced the output: %q", res.Output)
	}
}

// Tool output carries page contents, file contents and command results. The lookup is keyed on an
// id the model states, so without session scoping one session could read another's evidence by
// naming its call id.
func TestRecallMemory_ToolOutputIsScopedToTheCallersSession(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "recall.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	seedToolCall(t, store, "sess-owner", "turn-owner", "call-7", "read_file", "OWNER-ONLY SECRET", "success")

	tool := NewMemoryRecallTool(store)
	res, err := tool.Execute(context.Background(), `{"tool_call_id":"call-7"}`, &Context{SessionID: "sess-other"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.Contains(res.Output, "OWNER-ONLY SECRET") {
		t.Fatal("a different session recalled this session's tool output")
	}
	if !strings.Contains(res.Output, `no tool result with tool_call_id "call-7"`) {
		t.Errorf("expected a not-found answer for a foreign call id, got: %q", res.Output)
	}
}

// A step that failed must not come back looking like a step that produced nothing: the turn needs
// the failure to decide whether to retry.
func TestRecallMemory_ToolOutputReportsAFailedStep(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "recall.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	seedToolCall(t, store, "sess-1", "turn-1", "call-9", "http_fetch", "error: 503 from upstream", "failed")

	tool := NewMemoryRecallTool(store)
	res, err := tool.Execute(context.Background(), `{"tool_call_id":"call-9"}`, &Context{SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res.Output, "503") || !strings.Contains(res.Output, "failed") {
		t.Fatalf("recall lost the failure or its output: %q", res.Output)
	}
}

func TestRecallMemory_UnknownToolCallIDReturnsErrorWithValidIDs(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "recall.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	seedToolCall(t, store, "sess-1", "turn-1", "call-alpha", "read_file", "config contents", "success")
	seedToolCall(t, store, "sess-1", "turn-1", "call-beta", "glob_files", "README.md", "success")

	tool := NewMemoryRecallTool(store)
	// Even if a caller also passes query, an unknown tool_call_id must report the invalid id
	// and list valid ids rather than falling back to a topic search (#263).
	res, err := tool.Execute(context.Background(), `{"tool_call_id":"NOPE","query":"Read the main config"}`, &Context{SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res.Output, `"NOPE"`) {
		t.Fatalf("expected unknown id NOPE in error, got: %q", res.Output)
	}
	if !strings.Contains(res.Output, "call-alpha") || !strings.Contains(res.Output, "call-beta") {
		t.Fatalf("expected valid ids call-alpha and call-beta in error, got: %q", res.Output)
	}
	if strings.Contains(res.Output, emptyRecallSignal) {
		t.Fatalf("must not fall back to topic recall_empty on unknown tool_call_id, got: %q", res.Output)
	}
}
