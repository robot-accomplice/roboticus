// Code organization: part of package agent's tests, split by responsibility (~500-line cap).
package agent

import (
	"context"
	"testing"

	"kopos/internal/llm"
)

// Every disposition the loop can record must carry its own account of what happened. A member with
// no entry would fall back to the "not described" narrative, which is honest but useless to the RCA
// reader the event exists for -- so the closed set and the narrative table are pinned together
// here, where adding a constant without its prose fails immediately.
func TestDraftRejectionNarratives_CoverEveryDisposition(t *testing.T) {
	all := []draftDisposition{
		dispositionRetriedWithToolsLive,
		dispositionSelfAdjudicatedRetryExhausted,
		dispositionShippedUnsupportedNoEvidence,
		dispositionWithheldStalePriorTurnContent,
		dispositionReplacedByToolEvidence,
		dispositionReplacedByHonestLimitation,
		dispositionReplacedByApprovalRefusal,
	}
	if len(draftRejectionNarratives) != len(all) {
		t.Fatalf("narrative table has %d entries for %d dispositions: a disposition without prose records the wrong account, and prose without a disposition is dead", len(draftRejectionNarratives), len(all))
	}
	seen := map[string]draftDisposition{}
	for _, d := range all {
		n, ok := draftRejectionNarratives[d]
		if !ok {
			t.Fatalf("disposition %q has no registered narrative", d)
		}
		if n.summary == "" || n.detail == "" {
			t.Fatalf("disposition %q has an empty narrative: %+v", d, n)
		}
		// Two dispositions sharing one sentence is exactly the defect this replaced: the reader
		// cannot tell a discarded draft from a shipped one.
		if prev, dup := seen[n.summary]; dup {
			t.Fatalf("dispositions %q and %q record the same summary %q", prev, d, n.summary)
		}
		seen[n.summary] = d
	}
}

// A rejected draft that SHIPS as the turn's answer must be recorded as having shipped.
//
// The recorded prose used to be fixed text written for the one call site that existed: "draft was
// not a substantive answer and was not committed" / "the draft was discarded and the loop retried
// with tools still live rather than shipping it". Three later paths ship the draft, and they
// recorded those same two sentences beside a disposition field saying shipped. Reconstructing the
// turn from recorded diagnostics -- the project's own RCA discipline -- then told the reader the
// opposite of what happened.
//
// This drives the real loop: a self-adjudicating judge rejects both drafts, the second rejection
// exhausts the turn's single recovery pass, and finalizeContent returns that rejected draft as the
// turn's answer. The assertions compare the prose recorded on the SHIPPING event against the prose
// recorded on the RETRY event: under the old fixed text they were byte-identical.
func TestDraftRejectionEvent_ProseMatchesWhatHappenedToTheDraft(t *testing.T) {
	const shippedDraft = "The sum of 2+2 is 4."
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "Two plus two makes four."},
			{Content: shippedDraft},
		},
	}
	deps := LoopDeps{
		// Rejects everything, as the measured self-adjudicating judge did to correct answers.
		DraftJudge: &scriptedJudge{verdicts: []bool{false, false}},
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
	}
	// JudgeIndependentlyRouted stays false: the judge takes the router's default, so the model
	// marks its own work and the one-recovery-pass rule applies. The same-route churn ceiling is
	// lifted so the turn reaches that rule: with the default of 2 the churn exit terminates first
	// and this path never runs.
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 5
	loop := NewLoop(cfg, deps)

	session := NewSession("sess-disposition", "agent-1", "TestBot")
	session.AddUserMessage("What is 2+2?")

	obs := &recordingObserver{}
	result, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != shippedDraft {
		t.Fatalf("result = %q, want the rejected draft %q shipped as the turn's answer", result, shippedDraft)
	}

	byDisposition := map[string]observerEvent{}
	for _, ev := range obs.events {
		if ev.eventType != "draft_rejected_as_answer" {
			continue
		}
		disposition, _ := ev.details["disposition"].(string)
		byDisposition[disposition] = ev
	}
	for _, want := range []draftDisposition{
		dispositionRetriedWithToolsLive,
		dispositionSelfAdjudicatedRetryExhausted,
		dispositionShippedUnsupportedNoEvidence,
	} {
		if _, ok := byDisposition[string(want)]; !ok {
			t.Fatalf("no draft_rejected_as_answer event with disposition %q; recorded: %v", want, byDisposition)
		}
	}

	shipped := byDisposition[string(dispositionShippedUnsupportedNoEvidence)]
	retried := byDisposition[string(dispositionRetriedWithToolsLive)]
	if shipped.summary == retried.summary || shipped.detail == retried.detail {
		t.Fatalf("the event for a SHIPPED draft records the same account as the event for a DISCARDED one:\n shipped summary=%q\n retried summary=%q\n shipped detail=%q\n retried detail=%q",
			shipped.summary, retried.summary, shipped.detail, retried.detail)
	}

	// Each event states its own disposition's account, so the sentence and the field agree.
	for disposition, ev := range byDisposition {
		want := narrativeFor(draftDisposition(disposition))
		if ev.summary != want.summary || ev.detail != want.detail {
			t.Fatalf("disposition %q recorded summary=%q detail=%q, want summary=%q detail=%q",
				disposition, ev.summary, ev.detail, want.summary, want.detail)
		}
	}
}
