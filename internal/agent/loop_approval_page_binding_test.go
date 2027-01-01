package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/agent/policy"
	"roboticus/internal/browser"
	"roboticus/internal/llm"
)

type stubPageBrowser struct {
	url string
}

func (b *stubPageBrowser) Start() error { return nil }
func (b *stubPageBrowser) Execute(context.Context, *browser.BrowserAction) browser.ActionResult {
	return browser.ActionResult{Success: true}
}
func (b *stubPageBrowser) CurrentRefs() []string { return []string{"e1"} }
func (b *stubPageBrowser) CurrentURL() string    { return b.url }

type captureApprovalObserver struct {
	events []capturedApprovalEvent
}

type capturedApprovalEvent struct {
	name    string
	level   string
	details map[string]any
}

func (o *captureApprovalObserver) RecordEvent(name, level, _, _ string, details map[string]any) string {
	o.events = append(o.events, capturedApprovalEvent{name: name, level: level, details: details})
	return ""
}

func (o *captureApprovalObserver) RecordTimedEvent(string, string, string, string, time.Time, string, map[string]any) string {
	return ""
}
func (o *captureApprovalObserver) SetSummaryField(string, any)         {}
func (o *captureApprovalObserver) IncrementSummaryCounter(string, int) {}

func TestSanitizedPageBinding(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://user:pass@Example.COM/pay/123?token=secret#top", "https://example.com/pay/123"},
		{"HTTPS://Shop.Example.com", "https://shop.example.com/"},
		{"  http://localhost:8080/forms/a?x=1  ", "http://localhost:8080/forms/a"},
		{"", ""},
		{"not a url", ""},
		{"/relative/path", ""},
	}
	for _, tc := range cases {
		if got := sanitizedPageBinding(tc.in); got != tc.want {
			t.Errorf("sanitizedPageBinding(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLoop_ApprovalPageBinding_RefusesStalePageOnResume(t *testing.T) {
	gatedTool := &namedTestTool{name: "browser_click", output: "clicked"}
	reg := NewToolRegistry()
	reg.Register(gatedTool)

	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"browser_click"},
	})
	br := &stubPageBrowser{url: "https://bank.example/transfer/1?token=secret#confirm"}

	toolCall := llm.ToolCall{
		ID:       "call-page-1",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"e1"}`},
	}

	session := NewSession("sess-page-stale", "agent-1", "TestBot")
	session.AddUserMessage("click confirm")

	newLoop := func(resp *llm.Response) *Loop {
		return NewLoop(DefaultLoopConfig(), LoopDeps{
			LLM:       &mockCompleter{responses: []*llm.Response{resp}},
			Tools:     reg,
			Approvals: approvals,
			Browser:   br,
			Context:   NewContextBuilder(DefaultContextConfig()),
		})
	}

	// Run 1: suspend on document A; binding must be captured without query/fragment.
	loop1 := newLoop(&llm.Response{Content: "clicking", ToolCalls: []llm.ToolCall{toolCall}})
	if _, err := loop1.Run(context.Background(), session); !errors.Is(err, ErrTurnSuspended) {
		t.Fatalf("run1: expected ErrTurnSuspended, got %v", err)
	}
	approvalID := loop1.suspended.approvalID
	if got := approvals.PageBinding(approvalID); got != "https://bank.example/transfer/1" {
		t.Fatalf("PageBinding = %q, want %q", got, "https://bank.example/transfer/1")
	}

	// Operator approves, but before resume the browser navigates to document B.
	if err := approvals.Approve(approvalID, "operator"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	br.url = "https://bank.example/transfer/2?other=1"

	obs := &captureApprovalObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	loop2 := newLoop(&llm.Response{Content: "stopped because page changed"})
	if _, err := loop2.Run(ctx, session); err != nil {
		t.Fatalf("run2: unexpected error: %v", err)
	}
	if gatedTool.calls != 0 {
		t.Fatalf("run2: browser_click must NOT execute on a different page; ran %d times", gatedTool.calls)
	}

	var staleEv *capturedApprovalEvent
	for i := range obs.events {
		if obs.events[i].name == "tool_call_approval_stale_page" {
			staleEv = &obs.events[i]
			break
		}
	}
	if staleEv == nil {
		t.Fatalf("expected tool_call_approval_stale_page event, got %+v", obs.events)
	}
	if got := staleEv.details["approved_page"]; got != "https://bank.example/transfer/1" {
		t.Errorf("approved_page = %v, want https://bank.example/transfer/1", got)
	}
	if got := staleEv.details["current_page"]; got != "https://bank.example/transfer/2" {
		t.Errorf("current_page = %v, want https://bank.example/transfer/2", got)
	}

	foundRefusal := false
	for _, m := range session.Messages() {
		if m.Role == "tool" && strings.Contains(m.Content, "Refusing to run the approved action on a different page") {
			foundRefusal = true
			if strings.Contains(m.Content, "token=secret") {
				t.Errorf("refusal leaked query string: %q", m.Content)
			}
		}
	}
	if !foundRefusal {
		t.Fatalf("expected model-visible refusal tool result in session messages")
	}
}

func TestLoop_ApprovalPageBinding_AllowsMatchingPageOnResume(t *testing.T) {
	gatedTool := &namedTestTool{name: "browser_click", output: "clicked"}
	reg := NewToolRegistry()
	reg.Register(gatedTool)

	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"browser_click"},
	})
	br := &stubPageBrowser{url: "https://bank.example/transfer/1?step=a"}

	toolCall := llm.ToolCall{
		ID:       "call-page-ok",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"e1"}`},
	}

	session := NewSession("sess-page-ok", "agent-1", "TestBot")
	session.AddUserMessage("click confirm")

	newLoop := func(resp *llm.Response) *Loop {
		return NewLoop(DefaultLoopConfig(), LoopDeps{
			LLM:       &mockCompleter{responses: []*llm.Response{resp}},
			Tools:     reg,
			Approvals: approvals,
			Browser:   br,
			Context:   NewContextBuilder(DefaultContextConfig()),
		})
	}

	loop1 := newLoop(&llm.Response{Content: "clicking", ToolCalls: []llm.ToolCall{toolCall}})
	if _, err := loop1.Run(context.Background(), session); !errors.Is(err, ErrTurnSuspended) {
		t.Fatalf("run1: expected ErrTurnSuspended, got %v", err)
	}
	if err := approvals.Approve(loop1.suspended.approvalID, "operator"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// Same scheme://host/path (only query differs) -> allowed.
	br.url = "https://bank.example/transfer/1?step=b"

	loop2 := newLoop(&llm.Response{Content: "done"})
	if _, err := loop2.Run(context.Background(), session); err != nil {
		t.Fatalf("run2: unexpected error: %v", err)
	}
	if gatedTool.calls != 1 {
		t.Fatalf("run2: expected browser_click to run once on matching page, ran %d times", gatedTool.calls)
	}
}
