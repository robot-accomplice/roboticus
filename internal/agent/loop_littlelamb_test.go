package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/browser"
	"roboticus/internal/llm"
)

// TestLoop_LittleLambBackstopForcesToolCall encodes the WHY (Rule 9): when the
// main model emits NO tool call on a tool-required turn, the pre-LittleLamb path
// finalizes as a non-tool turn (tool_call_count=0) and the model's ungrounded draft
// is what reaches the user. The LittleLamb backstop must make that turn reach the
// tool-call branch (ActionAct) instead, so the answer is grounded in real tool
// evidence. This is the shaping that has to work: the weak_model_floor guard that
// used to rewrite such turns downstream was removed for destroying correct answers,
// so there is no net behind this one.
func TestLoop_LittleLambBackstopForcesToolCall(t *testing.T) {
	// Stub sidecar: the /completion endpoint returns a valid, on-surface forced call.
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/completion" {
			t.Errorf("sidecar path = %q, want /completion", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": `{"name":"http_fetch","arguments":{"url":"https://example.org"}}`,
		})
	}))
	defer sidecar.Close()

	contextBuilder := NewContextBuilder(DefaultContextConfig())
	// Main model finalizes with prose and NO tool call — the empty-ToolCalls case
	// that strands a weak local turn at the floor guard.
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content:      "I can't access that link right now.",
			FinishReason: "stop",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:        mock,
		Context:    contextBuilder,
		LittleLamb: littlelamb.New(sidecar.URL, true),
	})

	session := NewSession("sess-littlelamb", "agent-1", "TestBot")
	session.AddUserMessage("Read https://example.org and summarize it.")
	// A non-empty selected tool surface makes req.Tools non-empty, the precondition
	// for the backstop (and for the main model to be expected to call a tool).
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}})

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	action, err := loop.think(ctx, session)
	if err != nil {
		t.Fatalf("think: %v", err)
	}
	if action != ActionAct {
		t.Fatalf("action = %v, want ActionAct (backstop forced a tool call)", action)
	}

	// The forced call must be on the session's assistant turn so it routes through
	// the canonical act/execute path — i.e. the turn now carries tool evidence.
	last := session.Messages()[len(session.Messages())-1]
	if len(last.ToolCalls) != 1 || last.ToolCalls[0].Function.Name != "http_fetch" {
		t.Fatalf("assistant turn tool calls = %+v, want a single http_fetch call", last.ToolCalls)
	}

	// RCA instrumentation (Rule 14): the forced backstop must be recorded.
	if !observerSawEvent(obs, "littlelamb_tool_call_forced") {
		t.Errorf("missing littlelamb_tool_call_forced RCA event; got %v", obs.events)
	}
}

// TestLoop_LittleLambBackstopFailOpen proves the backstop is FAIL-OPEN: when the
// sidecar errors, the turn is unchanged from the no-backstop path (no tool call,
// not ActionAct) so the existing honest-failure path still owns the outcome. The
// turn must NOT be blocked or errored by the backstop itself.
func TestLoop_LittleLambBackstopFailOpen(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer sidecar.Close()

	contextBuilder := NewContextBuilder(DefaultContextConfig())
	// Inadequate draft (false capability denial) so the narrowed trigger fires the router;
	// the router then errors, exercising the fail-open path this test guards.
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content:      "I can't access that link right now.",
			FinishReason: "stop",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:        mock,
		Context:    contextBuilder,
		LittleLamb: littlelamb.New(sidecar.URL, true),
	})

	session := NewSession("sess-littlelamb-failopen", "agent-1", "TestBot")
	session.AddUserMessage("Read https://example.org and summarize it.")
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}})

	action, err := loop.think(context.Background(), session)
	if err != nil {
		t.Fatalf("think must not error on a backstop failure (fail-open): %v", err)
	}
	if action == ActionAct {
		t.Fatalf("action = ActionAct; a failed backstop must not synthesize a tool call")
	}
}

func observerSawEvent(obs *recordingObserver, eventType string) bool {
	for _, e := range obs.events {
		if e.eventType == eventType {
			return true
		}
	}
	return false
}

// refStubBrowser is a minimal BrowserActuator that reports a fixed live ref set, standing in for a
// browser that has read a page (refs in hand) without launching Chrome.
type refStubBrowser struct{ refs []string }

func (b *refStubBrowser) Start() error { return nil }
func (b *refStubBrowser) Execute(_ context.Context, _ *browser.BrowserAction) browser.ActionResult {
	return browser.ActionResult{}
}
func (b *refStubBrowser) CurrentRefs() []string { return b.refs }
func (b *refStubBrowser) CurrentURL() string    { return "" }

// TestLoop_MidWebNarrateStopForcesActuation pins the narrate-stop perseverance fix AND its bound:
// mid-web-workflow (a live read set exists), a no-tool-call turn whose draft is PROMISSORY narration
// of the next action ("Next, I will fill in the first name field") is the finalize-instead-of-act
// failure the phrase-based draftWarrantsConstrainedRouter misses on a non-execution-classified turn;
// the mid-web trigger makes it an execution context so narration is force-routed to the constrained
// router. But a SUBSTANTIVE answer on the SAME turn (refs still live) must be trusted and kept -- the
// mid-web signal is an execution-context qualifier on the promissory branch, NOT a blanket override.
// Passing it as a blanket OR (the v1.6.0-HEAD bug) force-tooled correct final answers on every
// post-read turn, reinstating the v1.3.9 over-fire regression. The substantive-draft case below FAILS
// on that old code and passes only once the guard is restored.
func TestLoop_MidWebNarrateStopForcesActuation(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": `{"name":"browser_click","arguments":{"ref":"e12"}}`,
		})
	}))
	defer sidecar.Close()

	run := func(draft string, refs []string) (Action, *recordingObserver) {
		mock := &requestCapturingCompleter{responses: []*llm.Response{{Content: draft, FinishReason: "stop"}}}
		loop := NewLoop(DefaultLoopConfig(), LoopDeps{
			LLM:        mock,
			Context:    NewContextBuilder(DefaultContextConfig()),
			LittleLamb: littlelamb.New(sidecar.URL, true),
			Browser:    &refStubBrowser{refs: refs},
		})
		session := NewSession("sess-midweb", "agent-1", "TestBot")
		session.AddUserMessage("Open the listing and fill in the form.")
		session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "browser_click"}}})
		obs := &recordingObserver{}
		action, err := loop.think(llm.WithInferenceObserver(context.Background(), obs), session)
		if err != nil {
			t.Fatalf("think: %v", err)
		}
		return action, obs
	}

	// PROMISSORY narration ("Next, I will...") + live refs -> mid-web execution context -> forced.
	promissory := "Next, I will fill in the first name field."
	if action, obs := run(promissory, []string{"e12"}); action != ActionAct || !observerSawEvent(obs, "littlelamb_tool_call_forced") {
		t.Fatalf("mid-web promissory narration must force an actuation: action=%v events=%v", action, obs.events)
	}
	// SUBSTANTIVE answer + live refs -> the guard must KEEP it (regression case; fails on the
	// v1.6.0-HEAD blanket-OR that force-tooled every post-read turn).
	substantive := "The form shows the first name is already filled as Jon and the email field contains jon@example.com, so the application is complete."
	if action, obs := run(substantive, []string{"e12"}); action == ActionAct {
		t.Fatalf("a substantive answer on a web turn must NOT be force-tooled (v1.3.9 over-fire guard); got ActionAct events=%v", obs.events)
	}
	// Promissory narration with NO live ref set and not a direct-execution turn -> not forced.
	if action, _ := run(promissory, nil); action == ActionAct {
		t.Fatalf("without a live ref set a promissory draft must not be force-tooled off a plain turn; got ActionAct")
	}
}
