package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/llm"
)

// TestLoop_LittleLambSkipsOverFireOnSubstantiveDraft is the condition-6 / v1.3.9 regression
// guard: when the model already produced a SUBSTANTIVE direct answer, the constrained router
// must NOT run at all — even a sidecar that WOULD force a tool must never be consulted, so a
// weak local router can never force an irrelevant tool (soak-observed: get_memory_stats on a
// "repeat the values" turn) and degrade the correct answer into tool noise. The narrowing is
// stronger than augment-not-replace: the over-fire is prevented, not merely survived.
func TestLoop_LittleLambSkipsOverFireOnSubstantiveDraft(t *testing.T) {
	fired := false
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// If this is ever hit, LittleLamb was (wrongly) consulted on a substantive answer.
		fired = true
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": `{"name":"recall_memory","arguments":{"query":"values"}}`,
		})
	}))
	defer sidecar.Close()

	mock := &requestCapturingCompleter{responses: []*llm.Response{{
		Content:      "The three values are ID=9300, region=us-west-2, fee=$500.",
		FinishReason: "stop",
	}}}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:        mock,
		Context:    NewContextBuilder(DefaultContextConfig()),
		LittleLamb: littlelamb.New(sidecar.URL, true),
	})

	session := NewSession("sess-skip-substantive", "agent-1", "TestBot")
	session.AddUserMessage("What were the three values I gave you?")
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	obs := &recordingObserver{}
	action, err := loop.think(llm.WithInferenceObserver(context.Background(), obs), session)
	if err != nil {
		t.Fatalf("think: %v", err)
	}
	if fired {
		t.Fatalf("LittleLamb consulted the router on a SUBSTANTIVE answer (over-fire risk); it must skip")
	}
	if action == ActionAct {
		t.Fatalf("action = ActionAct: a tool was forced on a substantive answer (the over-fire this guards)")
	}
	if observerSawEvent(obs, "littlelamb_tool_call_forced") {
		t.Fatalf("littlelamb_tool_call_forced on a substantive answer (v1.3.9 over-fire); got %v", obs.events)
	}
	if !observerSawEvent(obs, "littlelamb_skipped_adequate_draft") {
		t.Errorf("expected littlelamb_skipped_adequate_draft (narrowing observability, Rule 14); got %v", obs.events)
	}
}

// TestLoop_LittleLambRecordsRouterInputAndDecision is the ABORT #4 guard (Rule 14):
// a forced call must record what the router SAW (conversation + draft) and CHOSE
// (arguments), so a future over-fire is replayable from recorded state. It fails if a
// refactor drops those keys.
func TestLoop_LittleLambRecordsRouterInputAndDecision(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": `{"name":"recall_memory","arguments":{"query":"values"}}`,
		})
	}))
	defer sidecar.Close()

	// An INADEQUATE draft (a false capability denial) so the narrowed trigger still fires the
	// router — that is when the RCA detail must be recorded.
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersNothing(),
		LLM:        &requestCapturingCompleter{responses: []*llm.Response{{Content: "I can't access that resource right now.", FinishReason: "stop"}}},
		Context:    NewContextBuilder(DefaultContextConfig()),
		LittleLamb: littlelamb.New(sidecar.URL, true),
	})
	session := NewSession("sess-ll-rca", "agent-1", "TestBot")
	session.AddUserMessage("do the thing")
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	obs := &recordingObserver{}
	if _, err := loop.think(llm.WithInferenceObserver(context.Background(), obs), session); err != nil {
		t.Fatalf("think: %v", err)
	}
	var forced *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "littlelamb_tool_call_forced" {
			forced = &obs.events[i]
		}
	}
	if forced == nil {
		t.Fatalf("missing littlelamb_tool_call_forced event; got %v", obs.events)
	}
	for _, k := range []string{"router_conversation", "router_draft", "tool_name", "tool_arguments"} {
		if _, ok := forced.details[k]; !ok {
			t.Errorf("forced-call event missing RCA detail %q (Rule 14); details = %v", k, forced.details)
		}
	}
}

// TestLoop_LittleLambFailOpenRecordsEvent is the ABORT #4 guard for the fail-open
// branch: a router error must be RECORDED (not only logged), so a steady-state
// degradation (wedged sidecar) is visible in recorded state.
func TestLoop_LittleLambFailOpenRecordsEvent(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer sidecar.Close()

	// Inadequate draft (false denial) so the narrowed trigger fires the router — the fire that
	// then errors is what must be RECORDED (not just logged).
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersNothing(),
		LLM:        &requestCapturingCompleter{responses: []*llm.Response{{Content: "I can't access it.", FinishReason: "stop"}}},
		Context:    NewContextBuilder(DefaultContextConfig()),
		LittleLamb: littlelamb.New(sidecar.URL, true),
	})
	session := NewSession("sess-ll-failopen-evt", "agent-1", "TestBot")
	session.AddUserMessage("do the thing")
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	obs := &recordingObserver{}
	if _, err := loop.think(llm.WithInferenceObserver(context.Background(), obs), session); err != nil {
		t.Fatalf("think must not error on a router failure (fail-open): %v", err)
	}
	if !observerSawEvent(obs, "littlelamb_route_failed") {
		t.Errorf("fail-open must record littlelamb_route_failed (Rule 14 / no-silent-failures); got %v", obs.events)
	}
}

// TestDraftWarrantsConstrainedRouter locks the condition-6 trigger narrowing: LittleLamb runs only
// on a draft that does not answer the request, never on a substantive direct answer — the
// distinction that stops the over-fire that degraded a correct answer to tool noise on a weak local
// primary. What protects the good answer is EVIDENCE, not a turn classification: an answer backed
// by real tool work is trusted even when the judge disagrees.
func TestDraftWarrantsConstrainedRouter(t *testing.T) {
	// Rewritten from a phrasing table to the CONTRACT. The old version enumerated drafts
	// ("I don't have access...", "Next, I will...") and asserted an outcome per wording, which is
	// the technique that let turn 054fe3b7 finalize fabricated tool-call prose: the model wrapped
	// a known placeholder in one line of text and every list missed it. What must hold is not
	// which words appear, but whether the draft is a supported answer.
	//
	// The drafts below are deliberately worded like the old list entries while the verdicts are
	// injected independently of them. A matcher reintroduced into this function would now get the
	// cases WRONG, which is the property a contract test should have.
	cases := []struct {
		name        string
		draft       string
		toolResults bool
		judge       DraftAnswerJudge
		want        bool
	}{
		{"empty draft always fires", "   ", false, &stubJudge{answers: true, known: true}, true},
		{"judged not-an-answer fires", "I don't have access to your email.", false, &stubJudge{answers: false, known: true}, true},
		{"judged an answer is trusted", "The vault token is LAMB-INWIN-7731.", false, &stubJudge{answers: true, known: true}, false},
		// A false denial is rescued wherever it happens. The execution-context qualifier this
		// function used to take narrowed that rescue to execution turns, which is precisely the
		// case the old inability list did NOT qualify — the qualifier belonged to the promissory
		// branch alone, and hoisting it in front of everything silently dropped coverage.
		{"a non-answer off an execution turn still fires", "Next, I will fill in the first name field.", false, &stubJudge{answers: false, known: true}, true},
		// Over-fire guard, restated after turn 8a121094: the judge is handed this turn's tool
		// output, so it affirms a report of real work — and where it has NO verdict, evidence
		// stands in. What no longer holds is evidence OUTRANKING a verdict: that made every
		// executing turn un-routable, which is every turn this router exists to rescue.
		{"over-fire guard: evidence-backed answer affirmed by an informed judge", "The form is fully filled and the application is submitted; confirmation number is A-4471.", true, &stubJudge{answers: true, known: true}, false},
		{"over-fire guard: evidence stands in when the judge has no verdict", "The form is fully filled and the application is submitted; confirmation number is A-4471.", true, &stubJudge{answers: false, known: false}, false},
		{"a judge-rejected draft fires even after tool work", recordedChurnDraft, true, &stubJudge{answers: false, known: true}, true},
		{"unknown verdict fires (fails closed)", "something ambiguous", false, &stubJudge{answers: true, known: false}, true},
		{"no judge wired fires (fails closed)", "something ambiguous", false, nil, true},
	}
	for _, c := range cases {
		sess := NewSession("s", "a", "B")
		sess.AddUserMessage("list the notes in my vault")
		if c.toolResults {
			sess.AddToolResult("c1", "list_directory", "notes.md", false)
		}
		got := draftWarrantsConstrainedRouter(context.Background(), c.judge, sess, "list the notes in my vault", c.draft)
		if got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// TestLLTailSnippet is the ABORT #3 guard: recentConversation truncation must keep the
// TAIL (the answerable referent is usually most recent) and never emit invalid UTF-8
// by byte-slicing through a multibyte rune.
func TestLLTailSnippet(t *testing.T) {
	// Keeps the tail (the referent), marks the cut.
	long := strings.Repeat("x", 100) + " REFERENT-9300"
	got := llTailSnippet(long, 20)
	if !strings.Contains(got, "REFERENT-9300") {
		t.Fatalf("tail (referent) must be kept, got %q", got)
	}
	if !strings.HasPrefix(got, "…") {
		t.Fatalf("truncation must be marked, got %q", got)
	}
	// Multibyte at the cut boundary: output must be valid UTF-8, not orphaned bytes.
	multi := strings.Repeat("a", 30) + strings.Repeat("中", 10) // 中 = 3 bytes each
	out := llTailSnippet(multi, 16)                            // cut lands mid-rune
	if !utf8.ValidString(out) {
		t.Fatalf("llTailSnippet must yield valid UTF-8, got invalid bytes: %q", out)
	}
	// Short input is returned untouched.
	if s := llTailSnippet("short", 100); s != "short" {
		t.Fatalf("short input must be returned as-is, got %q", s)
	}
}

// TestRecentConversation_TailKeptForLongMessage proves a long message renders its most
// recent content (where "repeat the values I just gave" referents live), not its head.
func TestRecentConversation_TailKeptForLongMessage(t *testing.T) {
	longWithReferentAtEnd := strings.Repeat("preamble. ", 200) + "FINAL-VALUES: 9300, us-west-2"
	req := &llm.Request{Messages: []llm.Message{
		{Role: "user", Content: longWithReferentAtEnd},
		{Role: "user", Content: "repeat those values"},
	}}
	got := recentConversation(req)
	if !strings.Contains(got, "FINAL-VALUES: 9300") {
		t.Fatalf("recentConversation must keep the message tail (the referent), got:\n%s", got)
	}
	if !utf8.ValidString(got) {
		t.Fatal("recentConversation must be valid UTF-8")
	}
}
