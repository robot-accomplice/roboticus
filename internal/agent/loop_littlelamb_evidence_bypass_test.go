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

// recordedChurnDraft is the draft turn 8a121094 emitted and re-emitted until the loop
// churn-terminated (state.db turn_diagnostic_events, seq 67/85/92, draft_len=100). It is
// byte-identical to the draft in the draft_answer_judge.go header, i.e. the turn 054fe3b7
// regression the judge was introduced to close.
const recordedChurnDraft = "Assistant content: [assistant message]\nAssistant requested tool browser_read_page with arguments {}."

// TestLoop_LittleLambRunsOnRejectedDraftDespiteEarlierToolEvidence encodes WHY the constrained
// router exists: it is the mechanism that turns a draft describing a tool call it never made into
// a real call. A turn mid-execution has already run tools, so gating the router on "has this turn
// produced tool evidence" switches the rescue off in exactly the situation it was built for.
//
// Recorded state being replayed (turn 8a121094, 2026-08-10 12:18:37 UTC, prod state.db):
//
//	tool_results=13, draft_len=100, judge_wired=true
//	littlelamb_skipped_adequate_draft  (seq 63, 84, 89, 91, 93)
//	draft_rejected_as_answer           (seq 67, 85, 92) disposition=retried_with_tools_live
//	loop_terminated reason_code=same_route_no_progress (seq 94)
//
// The two events report opposite verdicts on the same 100 bytes because only ONE of them asked
// the judge: draftIsSupportedAnswer returns true on toolResultCount>0 before the judge is reached.
// The property under test is that a draft the judge REJECTS reaches the router regardless of how
// much earlier tool work the turn did.
func TestLoop_LittleLambRunsOnRejectedDraftDespiteEarlierToolEvidence(t *testing.T) {
	consulted := false
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		consulted = true
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": `{"name":"browser_read_page","arguments":{}}`,
		})
	}))
	defer sidecar.Close()

	mock := &requestCapturingCompleter{responses: []*llm.Response{{
		Content:      recordedChurnDraft,
		FinishReason: "stop",
	}}}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		DraftJudge: answersNothing(), // recorded verdict: the judge rejected this draft
		LLM:        mock,
		Context:    NewContextBuilder(DefaultContextConfig()),
		LittleLamb: littlelamb.New(sidecar.URL, true),
	})

	session := NewSession("sess-churn-8a121094", "agent-1", "TestBot")
	session.AddUserMessage("Find CTO roles in Geneva and open the listing.")
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "browser_read_page"}}})
	// The 13 successful tool results the turn had accumulated before the churn began.
	for i := 0; i < 13; i++ {
		session.AddToolResult("tc", "browser_read_page", "page text", false)
	}

	obs := &recordingObserver{}
	if _, err := loop.think(llm.WithInferenceObserver(context.Background(), obs), session); err != nil {
		t.Fatalf("think: %v", err)
	}

	if observerSawEvent(obs, "littlelamb_skipped_adequate_draft") {
		t.Errorf("router skipped a judge-REJECTED draft as an 'adequate direct answer'; "+
			"the skip is decided by toolResultCount>0, not by any adequacy judgement. events=%v", obs.events)
	}
	if !consulted {
		t.Fatalf("constrained router was never consulted on a rejected draft with %d prior tool results; "+
			"this is the rescue path for a described-but-unmade tool call, and earlier tool work disabled it", 13)
	}
}
