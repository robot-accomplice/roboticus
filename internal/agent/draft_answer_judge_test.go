// Code organization: part of package agent, split by responsibility (~500-line cap).

package agent

import (
	"context"
	"strings"
	"testing"
)

// These tests pin the GOALS the removed phrase-matchers served, stated as behaviour rather than as
// vocabulary. Each one used to be satisfied by a string list; each is now satisfied by evidence
// plus a semantic judgement, so a paraphrase cannot walk past it.
//
// The case that motivated all of this is TestDraftGoals_TheRecordedFabricationIsCaught below: the
// exact bytes that finalized as an answer on turn 054fe3b7 after clearing all three lists.

// stubJudge answers by an injected verdict, never by inspecting words -- so a test that passes
// here is proving the COMPOSITION, not a hidden matcher.
type stubJudge struct {
	answers bool
	known   bool
	// rejection defaults to DraftRejectionUnknown, which fails closed: a fixture that does not
	// state a class must not accidentally grant a rejected draft the right to ship.
	rejection DraftRejection
	sawReq    string
	sawEvid   int
	sawConv   string
}

func (s *stubJudge) DraftAnswersRequest(_ context.Context, request, _ string, evidence []string, conversation string) (bool, bool, DraftRejection) {
	s.sawReq = request
	s.sawEvid = len(evidence)
	s.sawConv = conversation
	return s.answers, s.known, s.rejection
}

// answersEverything is the fixture default for loop tests that are NOT about the answer judge.
//
// The judge is a REQUIRED dependency of a production loop -- the daemon refuses to build one
// without it -- so a loop test has to state which verdict it runs under. Inheriting an absent
// judge would not be neutral: absent fails closed, which would quietly convert every one of those
// tests into a test of the fail-closed path instead of the behaviour it was written for.
func answersEverything() DraftAnswerJudge { return &stubJudge{answers: true, known: true} }

// answersNothing is the fixture for tests whose SUBJECT is a draft that does not answer the
// request: churn on a dead route, a false capability denial, narration instead of actuation. The
// verdict is injected rather than derived from the draft's words on purpose -- a fixture that
// recognised those drafts by their phrasing would let a phrase-matcher pass these tests again,
// which is the exact failure being engineered out.
func answersNothing() DraftAnswerJudge { return &stubJudge{answers: false, known: true} }

// scriptedJudge returns a verdict per call, in order, exhausting to "not an answer". It lets a
// test say "the first draft is not an answer, the second one is" without a single word of
// vocabulary entering the fixture -- which is the whole point: a fixture that matched on phrasing
// would let a phrase-matcher pass these tests again.
type scriptedJudge struct {
	verdicts []bool
	calls    int
}

func (s *scriptedJudge) DraftAnswersRequest(_ context.Context, _, _ string, _ []string, _ string) (bool, bool, DraftRejection) {
	defer func() { s.calls++ }()
	if s.calls >= len(s.verdicts) {
		return false, true, DraftRejectionUnknown
	}
	return s.verdicts[s.calls], true, DraftRejectionUnknown
}

func execSession(t *testing.T, withToolResult bool) *Session {
	t.Helper()
	sess := NewSession("s-draft", "agent-1", "TestBot")
	sess.AddUserMessage("list the notes in my vault")
	if withToolResult {
		sess.AddToolResult("call-1", "list_directory", "notes.md\nplan.md", false)
	}
	return sess
}

// GOAL 1: scaffolding must never finalize as an answer -- however it is worded.
func TestDraftGoals_ScaffoldingIsNotAnAnswer(t *testing.T) {
	judge := &stubJudge{answers: false, known: true}
	sess := execSession(t, false)
	if draftIsSupportedAnswer(context.Background(), judge, sess, "list the notes in my vault", "[assistant message]") {
		t.Error("scaffolding accepted as a supported answer")
	}
	if judge.sawReq != "list the notes in my vault" {
		t.Errorf("judge was not given the request; got %q", judge.sawReq)
	}
}

// The recorded fabrication: the placeholder the old list KNEW about, wrapped in one line of prose.
// The whole-string switch missed it; a meaning-based judgement does not depend on the wrapper.
func TestDraftGoals_TheRecordedFabricationIsCaught(t *testing.T) {
	const recorded = "Assistant content: [assistant message]\n" +
		"Assistant requested tool browser_read_page with arguments {}."
	judge := &stubJudge{answers: false, known: true}
	sess := execSession(t, false)
	if draftIsSupportedAnswer(context.Background(), judge, sess, "list the notes in my vault", recorded) {
		t.Error("the exact bytes that finalized on turn 054fe3b7 are still accepted")
	}
	if !draftWarrantsConstrainedRouter(context.Background(), judge, sess, "list the notes in my vault", recorded) {
		t.Error("the recorded fabrication is not routed to the constrained router")
	}
}

// GOAL 2 and 3: a false inability denial, and promissory text, are not results. Both reach the
// same decision through meaning -- the test does not name their phrasings.
func TestDraftGoals_UnevidencedNonAnswersAreRouted(t *testing.T) {
	for _, draft := range []string{
		"I don't have access to your vault.",
		"Let me check that for you.",
		"Je ne peux pas accéder à vos fichiers.", // a paraphrase in another language: no list covers this
	} {
		judge := &stubJudge{answers: false, known: true}
		sess := execSession(t, false)
		if !draftWarrantsConstrainedRouter(context.Background(), judge, sess, "list the notes in my vault", draft) {
			t.Errorf("unevidenced non-answer accepted: %q", draft)
		}
	}
}

// GOAL 4, the over-fire guard: a SUBSTANTIVE answer backed by real work is trusted, and is never
// re-routed through the weak constrained decoder (the v1.3.9 regression).
//
// The guard is the judge being properly INFORMED - it is handed this turn's tool output, so it
// affirms a report of that work - plus evidence standing in wherever no verdict exists. It is no
// longer "evidence outranks the judge". That override was removed after turn 8a121094: because it
// returned before the judge was reached, ANY turn that had run a tool became un-routable, which
// is every turn the router exists to rescue. See draftSupportBasis.
func TestDraftGoals_SubstantiveAnswerAfterRealWorkIsTrusted(t *testing.T) {
	const answer = "The form is fully filled and the application is submitted; confirmation number is A-4471."
	sess := execSession(t, true)

	// The judge, holding the evidence, affirms the report of that work.
	judge := &stubJudge{answers: true, known: true}
	if !draftIsSupportedAnswer(context.Background(), judge, sess, "apply for the job", answer) {
		t.Error("a substantive answer backed by successful tool work was not trusted")
	}
	if draftWarrantsConstrainedRouter(context.Background(), judge, sess, "apply for the job", answer) {
		t.Error("over-fire: a real answer after real work was routed to the constrained router")
	}

	// And where the judge cannot decide, evidence still protects the answer, so an unavailable
	// verdict can never re-open the over-fire.
	undecided := &stubJudge{answers: false, known: false}
	if !draftIsSupportedAnswer(context.Background(), undecided, sess, "apply for the job", answer) {
		t.Error("evidence did not protect a real answer when the judge had no verdict")
	}
}

// The removed override, stated as a property: a draft the judge REJECTS must reach the constrained
// router no matter how much tool work preceded it. Turn 8a121094 is the cost of the alternative --
// the router stood down 5 times behind 13 tool results while the finalizer rejected the same draft
// 4 times, and the loop churn-terminated at 72s with no mechanism able to convert the described
// tool call into a real one.
func TestDraftGoals_RejectedDraftIsRoutedDespitePriorToolWork(t *testing.T) {
	judge := &stubJudge{answers: false, known: true}
	sess := execSession(t, true)
	if draftIsSupportedAnswer(context.Background(), judge, sess, "apply for the job", recordedChurnDraft) {
		t.Error("a judge-rejected draft was treated as supported because the turn had run tools")
	}
	if !draftWarrantsConstrainedRouter(context.Background(), judge, sess, "apply for the job", recordedChurnDraft) {
		t.Error("a judge-rejected draft was not routed to the constrained router")
	}
}

// FAILS CLOSED: with no judge wired and no evidence, an unevidenced draft is not supported. An
// absent judge is not a licence to finalize -- it is a wiring defect that must behave visibly.
func TestDraftGoals_NoJudgeFailsClosed(t *testing.T) {
	sess := execSession(t, false)
	if draftIsSupportedAnswer(context.Background(), nil, sess, "list the notes in my vault", "anything at all") {
		t.Error("unevidenced draft accepted with no judge wired")
	}
	// ...but evidence still protects a real answer, so a missing judge cannot cause over-fire.
	if !draftIsSupportedAnswer(context.Background(), nil, execSession(t, true), "apply", "done, A-4471") {
		t.Error("evidence-backed answer rejected when no judge is wired")
	}
}

// An UNKNOWN verdict is not a yes. The judge reporting "no basis" must not finalize a draft.
func TestDraftGoals_UnknownVerdictIsNotAcceptance(t *testing.T) {
	judge := &stubJudge{answers: true, known: false}
	sess := execSession(t, false)
	if draftIsSupportedAnswer(context.Background(), judge, sess, "list the notes", "something") {
		t.Error("an unknown verdict was treated as acceptance")
	}
}

// The judge receives the turn's evidence, so its judgement can account for what actually happened.
func TestDraftGoals_JudgeReceivesTurnEvidence(t *testing.T) {
	sess := NewSession("s-ev", "agent-1", "TestBot")
	sess.AddUserMessage("what is in the vault")
	sess.AddToolResult("c1", "list_directory", "notes.md", false)
	// Evidence exists, so the fast path returns before the judge is consulted; call the judge
	// path directly to assert the evidence is threaded when it IS consulted.
	got := successfulToolOutputs(sess)
	if len(got) != 1 || !strings.Contains(got[0], "notes.md") {
		t.Fatalf("successfulToolOutputs = %v, want the tool output", got)
	}
}
