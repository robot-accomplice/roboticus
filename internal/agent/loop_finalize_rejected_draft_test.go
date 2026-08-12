package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// classifyingJudge rejects every draft with a stated rejection class. The class is INJECTED, never
// derived from the draft's words: a fixture that recognised scaffolding by its phrasing would let a
// phrase-matcher pass these tests, which is the exact failure this judge replaced.
type classifyingJudge struct{ rejection DraftRejection }

func (c *classifyingJudge) DraftAnswersRequest(_ context.Context, _, _ string, _ []string, _ string) (bool, bool, DraftRejection) {
	return false, true, c.rejection
}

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

// A draft rejected on QUALITY is still the turn's answer when there is nothing to replace it with.
//
// WHY THIS MATTERS (recorded, turn 2a90af5473ec8ed0b38242b4fbfb2728). The model answered "Greet me
// briefly." with "Hello there! How can I assist you today?" -- a correct answer. The judge ruled it
// "does not directly greet the user in one short sentence as requested", which its own rubric
// contradicts. think discarded the draft, the loop churn-terminated, and finalizeContent found the
// turn empty and shipped canned text. The operator got "I wasn't able to produce an answer" instead
// of a correct greeting.
//
// finalizeContent ALREADY decided this case the other way at its own rejection site: with no tool
// evidence, "substituting canned text would trade a possibly-good answer for a certainly-empty one
// on nothing more than a judge's say-so". That policy was unreachable because the draft it needed
// had been thrown away one layer up. The judge does not have to be WRONG for this to bite; it only
// has to be wrong once.
func TestFinalizeContent_ShipsQualityRejectedDraftWhenNothingCanReplaceIt(t *testing.T) {
	const draft = "Hello there! How can I assist you today?"
	l := &Loop{}
	l.rememberRejectedDraft(draft, DraftRejectionQuality)

	got := l.finalizeContent(context.Background(), sessionWithRejectedTurn())

	if strings.Contains(got, "wasn't able to produce an answer") {
		t.Fatalf("a correct answer was replaced by canned text on the judge's say-so: %q", got)
	}
	if got != draft {
		t.Fatalf("finalizeContent = %q, want the rejected draft %q", got, draft)
	}
}

// A draft rejected by KIND is scaffolding and must never ship, at any exit. This is the other half
// of the distinction: without it, retaining rejected drafts would surface placeholders like
// "[agent message]" as answers -- which is what TestLoop_TerminatesSameRouteNoProgressChurn pins.
func TestFinalizeContent_NeverShipsKindRejectedScaffolding(t *testing.T) {
	l := &Loop{}
	l.rememberRejectedDraft("[agent message]", DraftRejectionKind)

	got := l.finalizeContent(context.Background(), sessionWithRejectedTurn())

	if strings.Contains(got, "[agent message]") {
		t.Fatalf("scaffolding shipped as the turn's answer: %q", got)
	}
}

// An UNCLASSIFIED rejection fails closed: unknown is treated as scaffolding, not as quality. A judge
// that stops emitting the class (an older model, a truncated verdict) must not silently start
// shipping every draft it rejects.
func TestFinalizeContent_UnclassifiedRejectionFailsClosed(t *testing.T) {
	l := &Loop{}
	l.rememberRejectedDraft("some rejected text", DraftRejectionUnknown)

	got := l.finalizeContent(context.Background(), sessionWithRejectedTurn())

	if strings.Contains(got, "some rejected text") {
		t.Fatalf("an unclassified rejection shipped; unknown must fail closed: %q", got)
	}
	if !strings.Contains(got, "wasn't able to produce an answer") {
		t.Fatalf("want the honest limitation for an unclassified rejection, got %q", got)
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

// A turn that DID run tools keeps the honest limitation rather than shipping a rejected draft, even
// a quality-rejected one. This is the 054fe3b7 class: a draft describing work it did not do, behind
// real tool activity. The tool-evidence axis is what lets the two policies be reconciled at all.
func TestFinalizeContent_RejectedDraftDoesNotShipWhenToolEvidenceExists(t *testing.T) {
	s := sessionWithRejectedTurn()
	s.AddToolResult("call-0", "browser_read_page", "   ", false)

	l := &Loop{}
	l.rememberRejectedDraft("I have read the page and submitted the form, confirmation A-4471.", DraftRejectionQuality)

	got := l.finalizeContent(context.Background(), s)

	if strings.Contains(got, "A-4471") {
		t.Fatalf("a rejected draft shipped behind tool evidence; that is the fabrication class: %q", got)
	}
}

// End-to-end through Run: a turn whose every draft is rejected on QUALITY, on a route that keeps
// churning, still returns the model's own words rather than canned text.
//
// The direct finalizeContent tests above pin the decision; this one pins the WIRING between think's
// retention and that decision, which is where the defect actually lived. It is deliberately the same
// shape as TestLoop_TerminatesSameRouteNoProgressChurn -- the two differ only in the rejection class,
// and they must land on opposite outcomes: scaffolding withheld, a real answer delivered.
func TestLoop_ChurnStillDeliversAQualityRejectedAnswer(t *testing.T) {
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
	loop := NewLoop(cfg, LoopDeps{
		DraftJudge: &classifyingJudge{rejection: DraftRejectionQuality},
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-quality-churn", "agent-1", "TestBot")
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

func (c *countingJudge) DraftAnswersRequest(_ context.Context, _, _ string, _ []string, _ string) (bool, bool, DraftRejection) {
	c.calls++
	return false, true, DraftRejectionQuality
}

// One turn must not hold two verdicts about the same content.
//
// WHY (recorded, turn 218738ab): the memo keyed on the RAW draft bytes, so the same answer emitted
// with different surrounding whitespace missed the memo, the judge was asked again, and it answered
// the opposite way -- rejecting "Two." for lacking "explanation or context" against a prompt that
// said "One word.", then accepting the identical answer moments later in the same turn. Memoizing
// exists precisely to stop that, and a trivial re-wrapping defeated it.
func TestMemoizingJudge_OneVerdictPerTurnAcrossWhitespaceVariants(t *testing.T) {
	inner := &countingJudge{}
	m := newMemoizingJudge(inner)

	for _, variant := range []string{"Two.", "  Two.  ", "Two.\n", "\tTwo."} {
		_, _, rejection := m.DraftAnswersRequest(context.Background(), "What is 2+2? One word.", variant, nil, "")
		if rejection != DraftRejectionQuality {
			t.Fatalf("variant %q got rejection %q, want a stable verdict", variant, rejection)
		}
	}
	if inner.calls != 1 {
		t.Fatalf("judge consulted %d times for one answer; want 1, or the turn can hold contradictory verdicts", inner.calls)
	}
}

// think must retain only what finalizeContent may act on: a quality rejection is kept, a kind
// rejection is not. Pinned at the retention seam so the two halves cannot drift apart.
func TestRememberRejectedDraft_KeepsQualityOnlyAndKeepsTheLatest(t *testing.T) {
	l := &Loop{}
	l.rememberRejectedDraft("[agent message]", DraftRejectionKind)
	if got := l.lastRejectedDraft(); got != "" {
		t.Fatalf("kind rejection retained %q, want none", got)
	}

	l.rememberRejectedDraft("first real attempt", DraftRejectionQuality)
	l.rememberRejectedDraft("second real attempt", DraftRejectionQuality)
	if got := l.lastRejectedDraft(); got != "second real attempt" {
		t.Fatalf("lastRejectedDraft = %q, want the most recent quality rejection", got)
	}

	// A later scaffolding rejection must not erase a real candidate already in hand.
	l.rememberRejectedDraft("[agent message]", DraftRejectionKind)
	if got := l.lastRejectedDraft(); got != "second real attempt" {
		t.Fatalf("a kind rejection erased the retained answer: %q", got)
	}
}
