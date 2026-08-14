package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// sessionWithRejectedTurn rebuilds the terminal state recorded in the 2026-08-12 local-chat-host
// soak: a PRIOR turn that was answered, then a current turn whose every draft the answer judge
// rejected, so nothing was ever committed for it, and no tool ran.
func sessionWithRejectedTurn() *Session {
	s := NewSession("sess-rejected-draft", "agent-1", "TestBot")
	s.AddUserMessage("Name a color.")
	s.AddAssistantMessage("Blue.", nil)
	s.AddUserMessage("Greet me briefly.")
	return s
}

// A SELF-ADJUDICATING judge's rejection must not destroy the turn's only candidate answer.
//
// WHY THE ROUTE DECIDES THIS (measured, 2026-08-12). With agent.grounding_judge_model unset the
// judge takes the router's default -- the same route that produced the draft -- so the model marks
// its own work. Two live soak runs recorded what that verdict is worth: "Blue." rejected for "Name a
// color." as a "bare restatement of the task", "The sum of 2+2 is 4." rejected as "describes
// calculation instead of just providing the sum", and 4-5 of 9 turns reaching the operator as "I
// wasn't able to produce an answer" with a correct answer discarded behind each one.
//
// finalizeContent ALREADY decided this case the right way at its own rejection site: with no tool
// evidence, "substituting canned text would trade a possibly-good answer for a certainly-empty one
// on nothing more than a judge's say-so". That policy was unreachable, because think discarded the
// draft it needed one layer up.
func TestFinalizeContent_ShipsRejectedDraftWhenTheJudgeIsNotIndependentlyRouted(t *testing.T) {
	const draft = "Hello there! How can I assist you today?"
	l := &Loop{}
	l.rememberRejectedDraft(draft)

	got := l.finalizeContent(context.Background(), sessionWithRejectedTurn())

	if strings.Contains(got, "wasn't able to produce an answer") {
		t.Fatalf("a correct answer was replaced by canned text on a self-adjudicating judge's say-so: %q", got)
	}
	if got != draft {
		t.Fatalf("finalizeContent = %q, want the rejected draft %q", got, draft)
	}
}

// An INDEPENDENTLY ROUTED judge keeps its full authority: its rejection is a real second opinion,
// so nothing is retained and the draft does not come back. The rule narrows to exactly the case
// where the verdict is not evidence, and must not become a general licence to ship rejected drafts.
func TestFinalizeContent_IndependentlyRoutedJudgeKeepsItsAuthority(t *testing.T) {
	l := &Loop{config: LoopConfig{JudgeIndependentlyRouted: true}}
	l.rememberRejectedDraft("Hello there! How can I assist you today?")

	if got := l.lastRejectedDraft(); got != "" {
		t.Fatalf("a draft was retained despite an independent judge rejecting it: %q", got)
	}

	got := l.finalizeContent(context.Background(), sessionWithRejectedTurn())
	if !strings.Contains(got, "wasn't able to produce an answer") {
		t.Fatalf("want the honest limitation when an independent judge rejected the draft, got %q", got)
	}
}

// The stale-echo guard survives: with no draft this turn, the PREVIOUS turn's answer is still never
// returned as this turn's (a stored codename answered "4." from the preceding "what is 2+2?").
func TestFinalizeContent_StillWithholdsPriorTurnContentWhenNoDraftExists(t *testing.T) {
	got := (&Loop{}).finalizeContent(context.Background(), sessionWithRejectedTurn())

	if strings.Contains(got, "Blue.") {
		t.Fatalf("the prior turn's answer leaked as this turn's: %q", got)
	}
	if !strings.Contains(got, "wasn't able to produce an answer") {
		t.Fatalf("want the honest limitation when there is genuinely nothing to ship, got %q", got)
	}
}

// THE FABRICATION GUARD, at its real boundary: READABLE tool evidence.
//
// This is the 054fe3b7 class -- a draft describing work it did not do, behind real tool activity.
// The turn had SIXTEEN successful tool calls whose output was readable prose, and the protection is
// that finalizeContent synthesizes from that evidence and ships the synthesis, so the draft never
// gets the chance. That branch runs FIRST and is untouched by the rules below.
func TestFinalizeContent_RejectedDraftDoesNotShipBehindReadableToolEvidence(t *testing.T) {
	s := sessionWithRejectedTurn()
	s.AddToolResult("call-0", "browser_read_page", "Jordan Blake Kessler, Chief Technology Officer, Springfield.", false)

	l := &Loop{}
	l.rememberRejectedDraft("I have read the page and submitted the form, confirmation A-4471.")

	got := l.finalizeContent(context.Background(), s)

	if strings.Contains(got, "A-4471") {
		t.Fatalf("a rejected draft shipped in place of readable evidence; that is the fabrication class: %q", got)
	}
	if !strings.Contains(got, "Chief Technology Officer") {
		t.Fatalf("the readable tool evidence must be what ships, got %q", got)
	}
}

// Tool evidence that yields NOTHING USABLE is not a reason to destroy the turn's only answer.
//
// WHY (recorded, release soak suite 2026-08-12, burst-1 of the local-chat-host stage). The prompt was
// "What is 2+2? One word." The model drafted "The answer is two." -- correct -- the self-adjudicating
// judge rejected it, and because ONE tool result existed the turn shipped
// unsynthesizableEvidenceFallback instead: "I reached the sources but couldn't extract readable
// content from them". That notice is not merely a non-answer, it is FALSE about the turn -- nothing
// was sourcing anything, it was arithmetic -- and it cost the release gate.
//
// The bound was a PROXY. toolResultCount>0 stood in for "there is something to replace the draft
// with", but the branch above already computes the real condition and has already declined: if
// synthesis produced anything readable it returned it. Reaching here means no usable replacement
// exists, which is the same state as having no tools at all.
func TestFinalizeContent_ShipsRejectedDraftWhenToolEvidenceIsUnusable(t *testing.T) {
	const answer = "The answer is two."
	s := sessionWithRejectedTurn()
	s.AddToolResult("call-0", "browser_read_page", "   ", false)

	l := &Loop{}
	l.rememberRejectedDraft(answer)

	got := l.finalizeContent(context.Background(), s)

	if strings.Contains(got, "didn't return anything I could build an answer from") {
		t.Fatalf("a correct answer was replaced by a notice that is false about this turn: %q", got)
	}
	if got != answer {
		t.Fatalf("finalizeContent = %q, want the model's own answer %q", got, answer)
	}
}

// With nothing retained -- an independently routed judge, or no draft at all -- unusable tool
// evidence still reports the honest limitation. The rule adds a candidate; it does not remove the
// fallback.
func TestFinalizeContent_UnusableToolEvidenceStillReportsHonestlyWithNoCandidate(t *testing.T) {
	s := sessionWithRejectedTurn()
	s.AddToolResult("call-0", "browser_read_page", "   ", false)

	got := (&Loop{config: LoopConfig{JudgeIndependentlyRouted: true}}).finalizeContent(context.Background(), s)

	if !strings.Contains(got, "didn't return anything I could build an answer from") {
		t.Fatalf("want the honest limitation when nothing can replace the draft, got %q", got)
	}
}

// End-to-end through Run: a turn whose every draft a SELF-ADJUDICATING judge rejects, on a route
// that keeps churning, still returns the model's own words rather than canned text.
//
// Deliberately the same shape as TestLoop_TerminatesSameRouteNoProgressChurn, which pins the
// opposite outcome for an independently routed judge. The two differ only in that flag.
func TestLoop_ChurnStillDeliversAnAnswerWhenTheJudgeMarksItsOwnWork(t *testing.T) {
	const answer = "Hello there! How can I assist you today?"
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "m", Provider: "p", Content: answer},
			{Model: "m", Provider: "p", Content: answer},
			{Model: "m", Provider: "p", Content: answer},
			{Model: "m", Provider: "p", Content: answer},
			{Model: "m", Provider: "p", Content: answer},
		},
	}
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 2
	// JudgeIndependentlyRouted left false: the judge is unpinned, as it is by default.
	loop := NewLoop(cfg, LoopDeps{
		DraftJudge: answersNothing(),
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-selfjudge-churn", "agent-1", "TestBot")
	session.AddUserMessage("Greet me briefly.")

	result, err := loop.Run(llm.WithInferenceObserver(context.Background(), &recordingObserver{}), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != answer {
		t.Fatalf("Run = %q, want the model's own answer %q", result, answer)
	}
}

// countingJudge records how many times the real judge was actually consulted.
type countingJudge struct{ calls int }

func (c *countingJudge) DraftAnswersRequest(_ context.Context, _, _ string, _ []string, _ string) (bool, bool) {
	c.calls++
	return false, true
}

// One turn must not hold two verdicts about the same content.
//
// WHY (recorded, turn 218738ab): the memo keyed on the RAW draft bytes, so the same answer emitted
// with different surrounding whitespace missed the memo, the judge was asked again, and it answered
// the opposite way -- rejecting "Two." for lacking "explanation or context" against a prompt that
// said "One word.", then accepting the identical answer moments later in the same turn.
func TestMemoizingJudge_OneVerdictPerTurnAcrossWhitespaceVariants(t *testing.T) {
	inner := &countingJudge{}
	m := newMemoizingJudge(inner)

	for _, variant := range []string{"Two.", "  Two.  ", "Two.\n", "\tTwo."} {
		if _, known := m.DraftAnswersRequest(context.Background(), "What is 2+2? One word.", variant, nil, ""); !known {
			t.Fatalf("variant %q lost the verdict", variant)
		}
	}
	if inner.calls != 1 {
		t.Fatalf("judge consulted %d times for one answer; want 1, or the turn can hold contradictory verdicts", inner.calls)
	}
}

// Retention keeps the LATEST candidate, so a turn that re-drafts several times ships its most recent
// attempt rather than its first.
func TestRememberRejectedDraft_KeepsTheLatestCandidate(t *testing.T) {
	l := &Loop{}
	l.rememberRejectedDraft("first real attempt")
	l.rememberRejectedDraft("second real attempt")

	if got := l.lastRejectedDraft(); got != "second real attempt" {
		t.Fatalf("lastRejectedDraft = %q, want the most recent attempt", got)
	}
}

// countingRejectJudge rejects every draft and counts how often it was asked.
type countingRejectJudge struct{ calls int }

func (c *countingRejectJudge) DraftAnswersRequest(_ context.Context, _, _ string, _ []string, _ string) (bool, bool) {
	c.calls++
	return false, true
}

// A SELF-ADJUDICATING judge's rejection must not drive the retry loop either.
//
// The same rule already governs destruction: a verdict from the model that wrote the draft is not
// independent, so it does not get to throw the answer away. Re-running that model on its own say-so
// is the same error spending time instead of answers -- it is re-work with no new information.
//
// MEASURED on the 2026-08-13 release soak (baseline-primary, 76 turns, live state.db): the judge
// upheld 152 of 191 verdicts (80% rejected), 61 rejections forced a retry with tools live, 38 of 39
// loop terminations were same_route_no_progress, and the judge alone consumed 3853s of 14829s of
// model time (26%). Half the turns churned to termination rather than answering. The draft-rescue
// fix meant the ANSWER survived; the loop still paid every retry to get there, and that cost is
// what made the stage the longest in the suite.
func TestThink_SelfAdjudicatedRejectionDoesNotChurnTheLoop(t *testing.T) {
	judge := &countingRejectJudge{}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
		},
	}
	cfg := DefaultLoopConfig()
	// JudgeIndependentlyRouted false: the judge marks its own work, as it does unpinned.
	loop := NewLoop(cfg, LoopDeps{
		DraftJudge: judge,
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-selfjudge-nochurn", "agent-1", "TestBot")
	session.AddUserMessage("Name a color.")

	result, err := loop.Run(llm.WithInferenceObserver(context.Background(), &recordingObserver{}), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Blue." {
		t.Fatalf("Run = %q, want the model's answer", result)
	}
	// ONE recovery pass, then stand down. The bound is what matters, not an exact count: the loop
	// must not keep re-running the model against its own repeated verdict until the churn detector
	// kills the turn.
	if mock.callIdx > 3 {
		t.Fatalf("model generated %d times on a self-adjudicated rejection; the retry is bounded to one recovery pass", mock.callIdx)
	}
	// And it must FINISH rather than churn out. same_route_no_progress was 38 of 39 terminations
	// across 76 turns on the measured run; that is the outcome this bound removes.
	if strings.Contains(loop.DoneReason(), "churn") {
		t.Fatalf("turn churn-terminated instead of finishing: %q", loop.DoneReason())
	}
	// The judge is asked once for one draft (memoized), not once per retry.
	if judge.calls > 1 {
		t.Fatalf("judge consulted %d times for one draft; it took 26%% of model time on the measured run", judge.calls)
	}
}

// An INDEPENDENTLY ROUTED judge keeps its retry authority: its rejection is a real second opinion,
// so the loop should still re-run with tools live and try to do better.
func TestThink_IndependentRejectionStillDrivesTheRetry(t *testing.T) {
	judge := &countingRejectJudge{}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
			{Model: "m", Provider: "p", Content: "Blue."},
		},
	}
	cfg := DefaultLoopConfig()
	cfg.JudgeIndependentlyRouted = true
	loop := NewLoop(cfg, LoopDeps{
		DraftJudge: judge,
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-independent-retry", "agent-1", "TestBot")
	session.AddUserMessage("Name a color.")

	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), &recordingObserver{}), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mock.callIdx < 2 {
		t.Fatalf("model generated %d times; an independent rejection must still drive the retry", mock.callIdx)
	}
}

// A FAILED tool result is not evidence, and must never be synthesized into the turn's answer.
//
// RECORDED (release soak 2026-08-13, baseline-primary, session 611c62e1). Asked "what default
// quality threshold should count as pass for benchmark rows?", the turn answered:
//
//	no files matched
//	no files matched
//	Error: error: invalid glob pattern: pattern is required
//
// Raw tool-failure output delivered as prose, to a question about thresholds. synthesizeFromToolResults
// joined the failed calls' output and ToolOutputLacksReadableContent passed it, because an error
// string reads as text. That is the readable-evidence branch -- the one that outranks the model's own
// draft -- shipping machine noise as the answer.
//
// The fix reads the executor's OWN verdict (llm.Message.ToolFailed), whose doc says it exists "so
// downstream consumers read the call outcome instead of re-deriving it from the output text".
// Matching "Error:" in the output would be that re-derivation, and would break the day a tool
// rephrased its failure.
func TestFinalizeContent_NeverSynthesizesAnAnswerFromFailedToolResults(t *testing.T) {
	s := NewSession("sess-failed-tools", "agent-1", "TestBot")
	s.AddUserMessage("What default quality threshold should count as pass for benchmark rows?")
	s.AddToolResult("call-0", "glob_files", "no files matched", true)
	s.AddToolResult("call-1", "glob_files", "error: invalid glob pattern: pattern is required", true)

	got := (&Loop{}).finalizeContent(context.Background(), s)

	for _, leaked := range []string{"no files matched", "invalid glob pattern"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("failed tool output shipped as the turn's answer (%q): %q", leaked, got)
		}
	}
}

// A SUCCESSFUL tool result is still synthesized: the rule keys on the executor's verdict, not on
// how the output happens to read, so genuine evidence is unaffected.
func TestFinalizeContent_StillSynthesizesFromSuccessfulToolResults(t *testing.T) {
	s := NewSession("sess-ok-tools", "agent-1", "TestBot")
	s.AddUserMessage("Who is the CTO?")
	s.AddToolResult("call-0", "browser_read_page", "Jordan Blake Kessler, Chief Technology Officer, Springfield.", false)

	got := (&Loop{}).finalizeContent(context.Background(), s)

	if !strings.Contains(got, "Chief Technology Officer") {
		t.Fatalf("successful tool evidence must still be synthesized, got %q", got)
	}
}

// The unsynthesizable-evidence notice must not claim work the turn did not do.
//
// RECORDED (release soak 2026-08-13, session 611c62e1). Asked "Narrow it again to what happens after
// a user interrupts a topic with a tool request" -- a continuity question involving no sources at
// all -- the turn answered "I reached the sources but couldn't extract readable content from them".
// The same falsehood appeared on burst-1 of the local-chat-host stage against "What is 2+2?".
//
// A framework notice that states something untrue about the turn is worse than a non-answer: it is
// unfalsifiable-sounding, it sends the operator looking for a source problem that does not exist,
// and it corrupts any RCA reading the transcript afterwards. The notice may only describe what the
// framework actually knows: tools ran and returned nothing usable.
func TestUnsynthesizableFallback_DoesNotClaimToHaveReachedSources(t *testing.T) {
	if strings.Contains(strings.ToLower(unsynthesizableEvidenceFallback), "reached the sources") {
		t.Fatalf("the notice asserts source-reading that may never have happened: %q", unsynthesizableEvidenceFallback)
	}
	// The degradation marker the answer-fidelity live soak forbids must survive the rewording, or
	// the soak silently stops catching canned answers (scripts/run-answer-fidelity-live-soak.py
	// CANNED_MARKERS).
	if !strings.Contains(unsynthesizableEvidenceFallback, "can't give a grounded answer") {
		t.Fatalf("the notice lost the marker the live soak forbids: %q", unsynthesizableEvidenceFallback)
	}
}

// The churn-termination exit must not discard the turn's only candidate answer either.
//
// RECORDED (release soak 2026-08-13, session 611c62e1, turn 0e61bcd5). The scenario turn "For this
// thread, call that narrowed concern continuity-under-interruption" is the ANCHOR: everything after
// it grades whether the anchor is preserved. It ended loop_terminated=same_route_no_progress ->
// withheld_stale_prior_turn_content -> "I wasn't able to produce an answer for that on this
// attempt." So the anchor was never established, and continuity_topic_anchor scored 0.0 measuring
// the model's recall of something the FRAMEWORK prevented it from committing.
//
// The retention added for the draft-adjudication exit did not cover this one: the churn check runs
// BEFORE that block, and a forced continuation can leave via another exit again. So the draft is
// retained where the verdict is COMPUTED, upstream of every exit, rather than at each of them.
func TestLoop_ChurnTerminationKeepsTheDraftAsACandidate(t *testing.T) {
	const answer = "Continuity-under-interruption it is."
	mock := &mockCompleter{responses: []*llm.Response{
		{Model: "m", Provider: "p", Content: answer},
		{Model: "m", Provider: "p", Content: answer},
		{Model: "m", Provider: "p", Content: answer},
		{Model: "m", Provider: "p", Content: answer},
		{Model: "m", Provider: "p", Content: answer},
	}}
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 1 // terminate on churn at the first repeat, before any other exit
	loop := NewLoop(cfg, LoopDeps{
		DraftJudge: answersNothing(), // self-adjudicating: JudgeIndependentlyRouted stays false
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
	})
	s := NewSession("sess-anchor", "agent-1", "TestBot")
	s.AddUserMessage("Name a color.")
	s.AddAssistantMessage("Blue.", nil)
	s.AddUserMessage("For this thread, call that narrowed concern continuity-under-interruption.")

	got, err := loop.Run(llm.WithInferenceObserver(context.Background(), &recordingObserver{}), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(got, "wasn't able to produce an answer") {
		t.Fatalf("the anchor turn shipped canned text; everything grading this thread now measures an anchor that was never set: %q", got)
	}
	if !strings.Contains(got, "Continuity-under-interruption") {
		t.Fatalf("Run = %q, want the model's own anchor text", got)
	}
}
