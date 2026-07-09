package pipeline

import "testing"

// TestVerificationGoalEvidenceIsOptional_WorldKnowledge (Gate 2): a subgoal the classifier
// judged a general-knowledge question is evidence-optional ONLY when the turn demands no
// grounding — every entity/artifact/freshness/policy guard still forces evidence. WHY: skip
// the wasted unsupported_subgoal repair on world-knowledge WITHOUT swallowing real evidence
// demands (the correctness regression that sank prior attempt (b)).
func TestVerificationGoalEvidenceIsOptional_WorldKnowledge(t *testing.T) {
	goal := "how does TCP congestion control work"
	base := VerificationContext{WorldKnowledgeSubgoals: map[string]bool{goal: true}}

	if !verificationGoalEvidenceIsOptional(goal, base) {
		t.Fatal("a world-knowledge subgoal with no grounding demand must be evidence-optional")
	}
	// A subgoal NOT classified world-knowledge stays evidence-requiring (the safe default).
	if verificationGoalEvidenceIsOptional("what is our current balance", base) {
		t.Fatal("a non-world-knowledge subgoal must still require evidence")
	}
	// Every evidence-requiring signal overrides the world-knowledge skip.
	overrides := map[string]func(*VerificationContext){
		"freshness":  func(c *VerificationContext) { c.RequiresFreshness = true },
		"policy":     func(c *VerificationContext) { c.PolicySensitive = true },
		"actionplan": func(c *VerificationContext) { c.RequiresActionPlan = true },
		"tool":       func(c *VerificationContext) { c.ToolResults = []ToolResultEntry{{}} },
	}
	for name, mut := range overrides {
		c := base
		mut(&c)
		if verificationGoalEvidenceIsOptional(goal, c) {
			t.Fatalf("%s signal must force evidence even for a world-knowledge subgoal", name)
		}
	}
}

// TestVerifyResponse_WorldKnowledgeSubgoalNotUnsupported: the end-to-end Gate 2 behaviour —
// a covered world-knowledge subgoal must not fire unsupported_subgoal against tangential
// retrieved evidence (and thereby trigger a wasted repair), while the SAME turn without the
// signal still fires it (proving the classification is the differentiator, not a blanket skip).
func TestVerifyResponse_WorldKnowledgeSubgoalNotUnsupported(t *testing.T) {
	goal := "how does TCP congestion control work"
	content := "TCP congestion control works by adjusting the congestion window via slow start and congestion avoidance."
	ctx := VerificationContext{
		Subgoals:               []string{goal},
		WorldKnowledgeSubgoals: map[string]bool{goal: true},
		EvidenceItems:          []string{"unrelated retrieved note about deploy history"},
	}
	if VerifyResponse(content, ctx).HasIssue("unsupported_subgoal") {
		t.Fatal("a world-knowledge subgoal must not fire unsupported_subgoal against tangential evidence")
	}

	control := ctx
	control.WorldKnowledgeSubgoals = nil
	if !VerifyResponse(content, control).HasIssue("unsupported_subgoal") {
		t.Fatal("control: without the world-knowledge signal the same turn SHOULD fire unsupported_subgoal")
	}
}

// TestWorldKnowledgeSubgoals_OnlyConfidentQuestionTasks: the set is exactly the confidently-
// classified general-knowledge TASK subgoals — conversational fragments are excluded (they are
// not coverage obligations at all) and non-question tasks are excluded (they keep requiring evidence).
func TestWorldKnowledgeSubgoals_OnlyConfidentQuestionTasks(t *testing.T) {
	got := worldKnowledgeSubgoals([]TypedSubgoal{
		{Text: "how does TCP work", Kind: SubgoalTask, WorldKnowledge: true},
		{Text: "what is our balance", Kind: SubgoalTask, WorldKnowledge: false},
		{Text: "who are you", Kind: SubgoalConversational, WorldKnowledge: true},
	})
	if !got["how does TCP work"] {
		t.Fatal("a confident world-knowledge task must be in the set")
	}
	if got["what is our balance"] {
		t.Fatal("a non-world-knowledge task must not be in the set")
	}
	if got["who are you"] {
		t.Fatal("conversational subgoals are excluded — not a coverage obligation")
	}
}
