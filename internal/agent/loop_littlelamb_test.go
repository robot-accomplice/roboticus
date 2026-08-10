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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersNothing(),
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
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

// TestLoop_NarrateStopForcesActuation pins the narrate-stop perseverance fix AND its bound. A
// no-tool-call turn whose draft narrates the next action instead of taking it ("Next, I will fill in
// the first name field") is the finalize-instead-of-act failure, and it must be force-routed to the
// constrained router. A SUBSTANTIVE answer on the same turn must be trusted and kept -- blanket-
// firing on every post-read turn (the v1.6.0-HEAD bug) reinstated the v1.3.9 over-fire regression.
//
// Rewritten from the mid-web variant. That version made a LIVE REF SET the thing that decided
// whether narration counted as inadequate, because the phrase-matcher underneath could not tell
// narration from conversation on its own and needed a turn classification to lean on. The judge
// decides on meaning, so the ref set no longer participates in the decision, and the case that
// asserted "no refs, therefore never fire" has inverted: it was never a property worth having, only
// the shape of the matcher's blind spot. The over-fire guard is unchanged and still asserted -- it
// is the JUDGE'S VERDICT and the evidence fast path that protect a good answer, not the turn's
// classification.
func TestLoop_NarrateStopForcesActuation(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": `{"name":"browser_click","arguments":{"ref":"e12"}}`,
		})
	}))
	defer sidecar.Close()

	run := func(draft string, refs []string, judge DraftAnswerJudge) (Action, *recordingObserver) {
		mock := &requestCapturingCompleter{responses: []*llm.Response{{Content: draft, FinishReason: "stop"}}}
		loop := NewLoop(DefaultLoopConfig(), LoopDeps{
			DraftJudge: judge,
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

	// Narration the judge rules is not an answer -> forced to actuate.
	promissory := "Next, I will fill in the first name field."
	if action, obs := run(promissory, []string{"e12"}, answersNothing()); action != ActionAct || !observerSawEvent(obs, "littlelamb_tool_call_forced") {
		t.Fatalf("narration mid-workflow must force an actuation: action=%v events=%v", action, obs.events)
	}
	// A substantive answer on the same turn -> KEPT. This is the v1.3.9 over-fire guard.
	substantive := "The form shows the first name is already filled as Jon and the email field contains jon@example.com, so the application is complete."
	if action, obs := run(substantive, []string{"e12"}, answersEverything()); action == ActionAct {
		t.Fatalf("a substantive answer on a web turn must NOT be force-tooled (v1.3.9 over-fire guard); got ActionAct events=%v", obs.events)
	}
	// Same narration with NO live ref set is STILL not an answer, and is still forced. The old
	// gate declined here, which is exactly how a false capability denial off a plain turn escaped
	// the rescue it was supposed to get.
	if action, _ := run(promissory, nil, answersNothing()); action != ActionAct {
		t.Fatalf("a draft that answers nothing must be force-routed whether or not a ref set is live; got %v", action)
	}
}
