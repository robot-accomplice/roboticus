package pipeline

import (
	"roboticus/internal/pipeline/classify"
	"testing"
)

// The typed-subgoal classifier decides kind from the embedding intent classifier's SEMANTIC
// verdict, never from phrase/word matching. These tests pin the deterministic part we own — the
// intent->kind mapping and the fail-open behavior. The embedding accuracy (does "am I a human
// operator or a Roboticus agent" land in IntentModelIdentity) is covered by the classifier's own
// calibration soak, not re-derived here with string matching.

func TestSubgoalKindForIntent_ConfidentConversationalExcluded(t *testing.T) {
	for _, in := range []classify.Intent{classify.IntentModelIdentity, classify.IntentChat, classify.IntentAcknowledgement, classify.IntentRolePlay} {
		if k := subgoalKindForIntent(in, 0.8); k != SubgoalConversational {
			t.Errorf("subgoalKindForIntent(%q, 0.8) = %v, want SubgoalConversational", in, k)
		}
	}
}

func TestSubgoalKindForIntent_TaskIntentsStayTask(t *testing.T) {
	for _, in := range []classify.Intent{
		classify.IntentQuestion, classify.IntentCommand, classify.IntentCodeGeneration, classify.IntentFileOperation,
		classify.IntentAnalysis, classify.IntentFinancialAction, classify.IntentSecurityAudit, classify.IntentSummarization,
	} {
		if k := subgoalKindForIntent(in, 0.8); k != SubgoalTask {
			t.Errorf("subgoalKindForIntent(%q, 0.8) = %v, want SubgoalTask", in, k)
		}
	}
}

func TestSubgoalKindForIntent_AbstainFailsOpenToTask(t *testing.T) {
	// The classifier's ambiguity sentinel is (IntentChat, 0). A zero-confidence verdict — even for
	// a conversational category — must NOT exclude the subgoal (fail open to task coverage).
	if k := subgoalKindForIntent(classify.IntentChat, 0); k != SubgoalTask {
		t.Errorf("abstain (IntentChat,0) = %v, want SubgoalTask", k)
	}
	if k := subgoalKindForIntent(classify.IntentModelIdentity, 0); k != SubgoalTask {
		t.Errorf("zero-confidence identity = %v, want SubgoalTask", k)
	}
	if k := subgoalKindForIntent(classify.Intent(""), 0); k != SubgoalTask {
		t.Errorf("empty intent = %v, want SubgoalTask", k)
	}
}

func TestClassifySubgoals_NilClassifierFailsOpenToTask(t *testing.T) {
	goals := []string{"who am I", "list files in /tmp", "what is the capital of Japan"}
	typed := classifySubgoals(nil, goals)
	for _, tg := range typed {
		if tg.Kind != SubgoalTask {
			t.Errorf("nil classifier: %q classified %v, want SubgoalTask (fail-open)", tg.Text, tg.Kind)
		}
	}
	if got := taskSubgoals(typed); len(got) != 3 {
		t.Errorf("taskSubgoals with nil classifier = %v, want all 3", got)
	}
}

func TestTaskSubgoals_FiltersToTaskOnly(t *testing.T) {
	typed := []TypedSubgoal{
		{Text: "who am I", Kind: SubgoalConversational},
		{Text: "list files in /tmp", Kind: SubgoalTask},
		{Text: "hello there", Kind: SubgoalConversational},
		{Text: "summarize the report", Kind: SubgoalTask},
	}
	got := taskSubgoals(typed)
	want := []string{"list files in /tmp", "summarize the report"}
	if len(got) != len(want) {
		t.Fatalf("taskSubgoals = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("taskSubgoals[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
