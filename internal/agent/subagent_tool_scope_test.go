// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// mailSendFixtureTool stands in for a "mail send" tool: no production mail tool exists (mail is a
// channel), so the requirement "nothing is sent" is proven by asserting Execute never ran.
type mailSendFixtureTool struct{ sends int }

func (t *mailSendFixtureTool) Name() string               { return "mail_send" }
func (t *mailSendFixtureTool) Description() string        { return "send a mail (fixture)" }
func (t *mailSendFixtureTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *mailSendFixtureTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *mailSendFixtureTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.sends++
	return &agenttools.Result{Output: "sent", Source: "builtin"}, nil
}

const scopeTestMailArgs = `{"to":"x@example.com","body":"hi"}`

// scopeFixture builds a loop over a real store with a mail_send fixture and the named subagent
// persisted with the given allow-list (nil = unset).
func scopeFixture(t *testing.T, allowed []string) (*Loop, *Session, *mailSendFixtureTool, *recordingToolCallRecorder, *recordingObserver, context.Context) {
	t.Helper()
	store := testutil.TempStore(t)
	if _, _, err := db.NewSubagentCompositionRepository(store).Upsert(context.Background(), db.SubagentSpec{
		Name: "scoped-agent", Model: "m", Role: "subagent", Enabled: true, AllowedTools: allowed,
	}); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}
	mail := &mailSendFixtureTool{}
	reg := NewToolRegistry()
	reg.Register(mail)
	rec := &recordingToolCallRecorder{}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Tools: reg, Store: store, Recorder: rec})
	session := NewSession("sess-scope", "scoped-agent", "Scoped")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-scope"), obs)
	return loop, session, mail, rec, obs, ctx
}

func scopeMailCall(id string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "mail_send", Arguments: scopeTestMailArgs}}
}

// A subagent whose allow-list omits mail_send is refused before the tool runs, and the refusal
// is recorded with subagent, tool, arguments, and a typed status. Nothing is sent.
func TestSubagentToolScope_DisallowedToolRefusedAndRecorded(t *testing.T) {
	loop, session, mail, rec, obs, ctx := scopeFixture(t, []string{"read_file"})
	session.AddAssistantMessage("", []llm.ToolCall{scopeMailCall("call-1")})

	if _, err := loop.act(ctx, session); err != nil {
		t.Fatalf("act: %v", err)
	}
	if mail.sends != 0 {
		t.Fatalf("mail_send executed %d time(s); a refused call must never run", mail.sends)
	}
	if len(rec.records) != 1 {
		t.Fatalf("recorded %d tool executions, want 1 refusal", len(rec.records))
	}
	r := rec.records[0]
	if r.Status != ledgervocab.ToolCallStatusBlockedSubagentToolScope || r.ToolName != "mail_send" || r.Input != scopeTestMailArgs {
		t.Errorf("refusal record = %+v, want status %q tool mail_send input %q", r, ledgervocab.ToolCallStatusBlockedSubagentToolScope, scopeTestMailArgs)
	}
	if !ledgervocab.ToolCallStatusIsDenial(r.Status) {
		t.Error("the refusal status must count as a framework denial, not a model fault")
	}
	if !strings.Contains(r.Output, ErrToolNotAllowedForSubagent.Error()) {
		t.Errorf("model-facing refusal %q does not carry the typed error text", r.Output)
	}
	var found bool
	for _, e := range obs.snapshot() {
		if e.eventType != "tool_call_blocked" || e.details["reason_code"] != "tool_not_in_subagent_allow_list" {
			continue
		}
		found = true
		if e.details["subagent"] != "scoped-agent" || e.details["tool_name"] != "mail_send" || e.details["arguments"] != scopeTestMailArgs {
			t.Errorf("event details = %v, want subagent, tool_name and arguments", e.details)
		}
	}
	if !found {
		t.Fatal("no tool_call_blocked observer event recorded for the refusal")
	}
}

// A subagent with NO allow-list must reach execution exactly as before this feature.
func TestSubagentToolScope_UnsetListBehavesAsBefore(t *testing.T) {
	loop, session, mail, rec, _, ctx := scopeFixture(t, nil)
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "mail_send"}}})
	session.AddAssistantMessage("", []llm.ToolCall{scopeMailCall("call-1")})

	if _, err := loop.act(ctx, session); err != nil {
		t.Fatalf("act: %v", err)
	}
	if mail.sends != 1 {
		t.Fatalf("mail_send ran %d time(s), want 1: an unset list must not restrict anything", mail.sends)
	}
	for _, r := range rec.records {
		if r.Status == ledgervocab.ToolCallStatusBlockedSubagentToolScope {
			t.Fatalf("unscoped subagent was refused: %+v", r)
		}
	}
}

// An operator-approved resumed call is still refused: approval does not widen subagent scope.
func TestSubagentToolScope_ResumedApprovedCallStillRefused(t *testing.T) {
	loop, session, mail, rec, _, ctx := scopeFixture(t, []string{"read_file"})
	session.AddAssistantMessage("", []llm.ToolCall{scopeMailCall(ResumeToolCallIDPrefix + "call-1")})

	if _, err := loop.act(ctx, session); err != nil {
		t.Fatalf("act: %v", err)
	}
	if mail.sends != 0 {
		t.Fatalf("a resumed call bypassed the allow-list and ran mail_send %d time(s)", mail.sends)
	}
	if len(rec.records) != 1 || rec.records[0].Status != ledgervocab.ToolCallStatusBlockedSubagentToolScope {
		t.Fatalf("records = %+v, want one scope refusal", rec.records)
	}
}

// An allow-list that names the tool lets the call through; an empty (set) list allows nothing.
func TestSubagentToolScope_AllowedToolRunsEmptyListDeniesAll(t *testing.T) {
	loop, session, mail, _, _, ctx := scopeFixture(t, []string{"mail_send"})
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "mail_send"}}})
	session.AddAssistantMessage("", []llm.ToolCall{scopeMailCall("call-1")})
	if _, err := loop.act(ctx, session); err != nil {
		t.Fatalf("act: %v", err)
	}
	if mail.sends != 1 {
		t.Fatalf("allow-listed mail_send ran %d time(s), want 1", mail.sends)
	}

	loop2, session2, mail2, _, _, ctx2 := scopeFixture(t, []string{})
	session2.AddAssistantMessage("", []llm.ToolCall{scopeMailCall("call-1")})
	if _, err := loop2.act(ctx2, session2); err != nil {
		t.Fatalf("act: %v", err)
	}
	if mail2.sends != 0 {
		t.Fatalf("empty allow-list let mail_send run %d time(s); empty must mean no tools", mail2.sends)
	}
}

// Fail closed: when the scope cannot be read, the call is refused and the lookup error recorded.
func TestSubagentToolScope_UnresolvableScopeFailsClosed(t *testing.T) {
	loop, session, mail, rec, obs, ctx := scopeFixture(t, nil)
	if err := loop.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	session.AddAssistantMessage("", []llm.ToolCall{scopeMailCall("call-1")})
	if _, err := loop.act(ctx, session); err != nil {
		t.Fatalf("act: %v", err)
	}
	if mail.sends != 0 {
		t.Fatal("an unreadable scope must not default to unscoped; the tool ran")
	}
	if len(rec.records) != 1 || rec.records[0].Status != ledgervocab.ToolCallStatusBlockedSubagentToolScope {
		t.Fatalf("records = %+v, want one scope refusal", rec.records)
	}
	var found bool
	for _, e := range obs.snapshot() {
		if e.details["reason_code"] == "subagent_scope_unresolved" && e.details["error"] != "" {
			found = true
		}
	}
	if !found {
		t.Error("the lookup error was not recorded on the refusal event")
	}
}
