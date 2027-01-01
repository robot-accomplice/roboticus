package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/llm"
)

// SHAPE-1: enforceGroundedActuationRef must re-ground (or drop) ONLY the fabricated actuation call,
// never the sibling calls at other indices. Replacing the whole ToolCalls slice with []{tc} or nil
// silently destroyed valid work the model requested in the same response.
func TestEnforceGroundedActuationRef_PreservesSiblings(t *testing.T) {
	tools := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_read_page"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_click"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_type"}},
	}
	// Response carries two VALID calls and one fabricated-ref actuation (idx 2, ref "fake" not in live set).
	baseCalls := func() []llm.ToolCall {
		return []llm.ToolCall{
			{Function: llm.ToolCallFunc{Name: "browser_read_page", Arguments: `{}`}},
			{Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"e0"}`}},
			{Function: llm.ToolCallFunc{Name: "browser_type", Arguments: `{"ref":"fake","text":"x"}`}},
		}
	}

	newLoop := func(sidecarBody string) *Loop {
		sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"content": sidecarBody})
		}))
		t.Cleanup(sidecar.Close)
		return NewLoop(DefaultLoopConfig(), LoopDeps{
			LLM:        &requestCapturingCompleter{responses: []*llm.Response{{Content: "x"}}},
			Context:    NewContextBuilder(DefaultContextConfig()),
			LittleLamb: littlelamb.New(sidecar.URL, true),
			Browser:    &refStubBrowser{refs: []string{"e0", "e5"}},
		})
	}

	req := &llm.Request{Tools: tools}

	t.Run("re-ground replaces only the fabricated call", func(t *testing.T) {
		loop := newLoop(`{"name":"browser_type","arguments":{"ref":"e5","text":"x"}}`)
		resp := &llm.Response{ToolCalls: baseCalls()}
		if !loop.enforceGroundedActuationRef(context.Background(), req, resp) {
			t.Fatal("expected a change")
		}
		if len(resp.ToolCalls) != 3 {
			t.Fatalf("sibling calls destroyed: got %d calls, want 3", len(resp.ToolCalls))
		}
		if resp.ToolCalls[0].Function.Name != "browser_read_page" || resp.ToolCalls[1].Function.Name != "browser_click" {
			t.Errorf("siblings not preserved in place: %+v", resp.ToolCalls)
		}
		if got := extractRefArg(resp.ToolCalls[2].Function.Arguments); got != "e5" {
			t.Errorf("fabricated call not re-grounded: ref=%q, want e5", got)
		}
	})

	t.Run("decline drops only the fabricated call", func(t *testing.T) {
		loop := newLoop(`{"name":"DIRECT_ANSWER"}`)
		resp := &llm.Response{ToolCalls: baseCalls()}
		if !loop.enforceGroundedActuationRef(context.Background(), req, resp) {
			t.Fatal("expected a change")
		}
		if len(resp.ToolCalls) != 2 {
			t.Fatalf("expected the two valid siblings to survive, got %d", len(resp.ToolCalls))
		}
		for _, c := range resp.ToolCalls {
			if extractRefArg(c.Function.Arguments) == "fake" {
				t.Error("fabricated call was not dropped")
			}
		}
	})

	t.Run("batch confabulation drops all additional fabricated calls while keeping valid siblings", func(t *testing.T) {
		loop := newLoop(`{"name":"browser_type","arguments":{"ref":"e5","text":"x"}}`)
		resp := &llm.Response{
			ToolCalls: []llm.ToolCall{
				{Function: llm.ToolCallFunc{Name: "browser_read_page", Arguments: `{}`}},
				{Function: llm.ToolCallFunc{Name: "browser_type", Arguments: `{"ref":"fake_email","text":"a@b.c"}`}},
				{Function: llm.ToolCallFunc{Name: "browser_type", Arguments: `{"ref":"fake_city","text":"Zurich"}`}},
				{Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"submit_button"}`}},
				{Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"e0"}`}},
			},
		}
		if !loop.enforceGroundedActuationRef(context.Background(), req, resp) {
			t.Fatal("expected a change")
		}
		// Valid read_page, grounded e5, and valid e0 survive; fake_city and submit_button are dropped.
		if len(resp.ToolCalls) != 3 {
			t.Fatalf("got %d calls, want 3 (read_page + grounded e5 + valid e0): %+v", len(resp.ToolCalls), resp.ToolCalls)
		}
		for _, c := range resp.ToolCalls {
			ref := extractRefArg(c.Function.Arguments)
			if ref == "fake_email" || ref == "fake_city" || ref == "submit_button" {
				t.Fatalf("fabricated ref %q survived batch shaping", ref)
			}
		}
	})
}
