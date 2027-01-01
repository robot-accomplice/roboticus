package tasksynth

import (
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/turntext"
	"testing"
)

func TestSynthesizeTaskState_TreatsColloquialGreetingAsConversational(t *testing.T) {
	result := SynthesizeTaskStateClassified("What's the good word?", 2, nil, socialLeaningTurn)
	if result.Intent != "conversational" {
		t.Fatalf("intent = %q, want conversational", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.RetrievalNeeded {
		t.Fatal("colloquial greeting should not require retrieval")
	}
}

func TestSynthesizeTaskState_TreatsWhatsNewAsConversational(t *testing.T) {
	result := SynthesizeTaskStateClassified("What's new, Duncan?", 2, nil, socialLeaningTurn)
	if result.Intent != "conversational" {
		t.Fatalf("intent = %q, want conversational", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.RetrievalNeeded {
		t.Fatal("phatic what's-new turn should not require retrieval")
	}
}

// A short imperative execution request (e.g. "rerun the daily briefing now") must
// classify as a task, not fall through the <50-char default to "conversational" —
// which routed it to social Conversation Mode with no tools and made the agent
// unable to act. Regression for the live cron rerun-as-greeting misclassification.
func TestSynthesizeTaskState_ExecutionRequestIsTask(t *testing.T) {
	prompts := []string{
		"please rerun the daily security briefing now",
		"run the health check",
		"execute the news_threat_monitor job",
		"restart the cron worker",
		"trigger the workspace cleanup",
		"launch the briefing job",
	}
	for _, prompt := range prompts {
		t.Run(prompt, func(t *testing.T) {
			result := SynthesizeTaskState(prompt, 1, nil)
			if result.Intent == "conversational" {
				t.Fatalf("intent = %q for %q, want a non-conversational (action) intent", result.Intent, prompt)
			}
		})
	}
}

func TestSynthesizeTaskState_GreetingDoesNotMaskFreshExternalInfoRequest(t *testing.T) {
	tests := []string{
		"Hello Duncan, what can you tell me about the weather in Mayran, Switzerland?",
		"Hey Duncan, what's the latest news about Acme?",
		"Good morning Duncan, what is the current exchange rate for USD to CHF?",
	}
	for _, prompt := range tests {
		t.Run(prompt, func(t *testing.T) {
			result := SynthesizeTaskStateClassified(prompt, 1, nil, liveWebLeaningTurn)
			if result.Intent != "question" {
				t.Fatalf("intent = %q, want question", result.Intent)
			}
			if result.RetrievalNeeded {
				t.Fatal("fresh external info request should use web evidence, not memory retrieval")
			}
		})
	}
}

func TestSynthesizeTaskState_SimpleDirectTaskDoesNotRequireRetrieval(t *testing.T) {
	result := SynthesizeTaskState("Create a new markdown document in the Obsidian vault for today's notes.", 2, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("simple direct vault authoring should not require retrieval")
	}
}

func TestSynthesizeTaskState_FilesystemAliasDefinitionIsContextSettingNotInspection(t *testing.T) {
	prompt := "For the rest of this session, 'target docs dir' means /Users/operator/code/roboticus/docs. When I ask for a count later, return only the number. Briefly acknowledge this setup."
	if turntext.LooksLikeFocusedInspectionTurn(prompt, true) {
		t.Fatal("filesystem alias definition should not be classified as focused inspection")
	}

	result := SynthesizeTaskState(prompt, 2, nil)
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("context-setting filesystem alias should not require retrieval")
	}
}

func TestSynthesizeTaskState_CountPromptIsTaskNotConversation(t *testing.T) {
	result := SynthesizeTaskState("Count markdown files recursively in /Users/operator/code and return only the number.", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
}

func TestClassifyComplexity_UsesStructureNotTechnicalKeywords(t *testing.T) {
	// Short prompt containing multiple technical nouns must not be upcast to
	// "complex" by keyword matching (KOP-24).
	if got := classifyComplexity("Summarize the architecture of the system pipeline workflow.", 1); got != "simple" {
		t.Fatalf("short prompt with technical nouns: got %q, want simple", got)
	}

	// Structural multi-step requests (>=3 subtasks) remain complex.
	multiStep := "1. Audit the database schema.\n2. Update the migration runner.\n3. Verify rollback safety."
	if got := classifyComplexity(multiStep, 1); got != "complex" {
		t.Fatalf("multi-step request: got %q, want complex", got)
	}
}

func TestSynthesizeTaskState_ComplexRepoInspectionStaysDirect(t *testing.T) {
	prompt := "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation."
	result := SynthesizeTaskState(prompt, 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("focused repo inspection should not require memory retrieval")
	}
}

func TestSynthesizeTaskState_OperationalCheckPromptIsTaskNotConversation(t *testing.T) {
	result := SynthesizeTaskState("Check the health of all integrations.", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
}

func TestSynthesizeTaskState_MemoryBackedProactiveActionUsesRetrieval(t *testing.T) {
	prompt := "Review your memories and see if there is some proactive action you can take without requiring substantial input from me."
	result := SynthesizeTaskState(prompt, 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if !result.RetrievalNeeded {
		t.Fatalf("RetrievalNeeded = false, want true; reason=%q", result.RetrievalReason)
	}
}

func TestSynthesizeTaskState_InspectionQuestionUsesFocusedTaskPath(t *testing.T) {
	// The embedder inspection head decides this turn (inspectionLeaningTurn);
	// no word list does. The soak proves the head on real prompts.
	result := SynthesizeTaskStateClassified("What's in your vault right now?", 1, nil, inspectionLeaningTurn)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("inspection-shaped question should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_WorkspaceVaultFollowupStaysInspectionTask(t *testing.T) {
	// The embedder inspection head decides this turn (inspectionLeaningTurn);
	// no word list does. The soak proves the head on real prompts.
	result := SynthesizeTaskStateClassified("What about the vault in your workspace?", 2, nil, inspectionLeaningTurn)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("workspace vault follow-up should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_DesktopVaultSummaryUsesInspectionTaskPath(t *testing.T) {
	// The embedder inspection head decides this turn (inspectionLeaningTurn);
	// no word list does. The soak proves the head on real prompts.
	result := SynthesizeTaskStateClassified("Please give me the briefest summary you can of the contents of the vault on my Desktop.", 1, nil, inspectionLeaningTurn)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("desktop vault summary should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_PathProjectListingUsesInspectionTaskPath(t *testing.T) {
	result := SynthesizeTaskState("What about a list of the projects in /Users/operator/code?", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("path-shaped project listing should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_TildeDistributionUsesInspectionTaskPath(t *testing.T) {
	result := SynthesizeTaskState("give me the file distribution in the folder ~", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("tilde-distribution inspection should not require retrieval by default")
	}
}

// A pure general-knowledge question must answer from model knowledge, not route
// into memory recall and falsely deflect on empty memory. Regression for the
// v1.4.1 fidelity RCA: task-synthesis defaulted retrieval_needed=true for every
// question ("question_default"), so a world-knowledge Q engaged recall_memory,
// found nothing, and emitted "I don't have any stored information ..." — a false
// capability denial. Lexical-question phrasings must NOT require retrieval.
func TestSynthesizeTaskState_GeneralKnowledgeQuestionAnswersFromModel(t *testing.T) {
	probes := []string{
		"Why do B-trees stay balanced as they grow?",
		"How does a bloom filter avoid false negatives?",
		"What is the difference between TCP and UDP protocols?",
		"Why does hashing give amortized O(1) lookups?",
	}
	for _, probe := range probes {
		t.Run(probe, func(t *testing.T) {
			result := SynthesizeTaskStateClassified(probe, 2, nil, questionLeaningTurn)
			if result.Intent != "question" {
				t.Fatalf("intent = %q, want question (precondition: probe must reach the question retrieval branch)", result.Intent)
			}
			if result.RetrievalNeeded {
				t.Fatalf("general-knowledge question should answer from model knowledge, not retrieve; reason=%q", result.RetrievalReason)
			}
		})
	}
}

// Faithful reproduction of the recorded RCA state: the exact probe classified as
// intent "question" via the embedding rescue (its lexical form starts with "In"
// and has no "?", so only the classifier margin routes it to the question
// branch). It must answer from model knowledge, not retrieve.
func TestSynthesizeTaskStateClassified_RCAAppendOnlyProbeAnswersFromModel(t *testing.T) {
	probe := "In two or three sentences, explain why append-only logs simplify crash recovery."
	cl := classify.TurnClassification{Classified: true, IntentQuestionMargin: classify.TurnIntentQuestionThreshold}
	result := SynthesizeTaskStateClassified(probe, 2, nil, cl)
	if result.Intent != "question" {
		t.Fatalf("intent = %q, want question (precondition: classifier margin must rescue the RCA probe to the question branch)", result.Intent)
	}
	if result.RetrievalNeeded {
		t.Fatalf("the RCA general-knowledge probe must answer from model knowledge, not retrieve; reason=%q", result.RetrievalReason)
	}
}

// A genuine memory-recall question must STILL route into retrieval — narrowing
// question_default for general knowledge must not regress questions that ask
// about what the user stored or told the agent earlier. The last probe is
// conceptual-shaped AND recall-shaped, exercising the user/session-context guard
// on the question branch itself.
func TestSynthesizeTaskState_MemoryRecallQuestionStillRetrieves(t *testing.T) {
	probes := []string{
		"What did I tell you to remember?",
		"Do you remember the access code I gave you earlier?",
		"What did we discuss about the deployment plan?",
		"How does the access code I gave you earlier work?",
	}
	for _, probe := range probes {
		t.Run(probe, func(t *testing.T) {
			result := SynthesizeTaskStateClassified(probe, 2, nil, questionLeaningTurn)
			if result.Intent != "question" {
				t.Fatalf("intent = %q, want question (precondition)", result.Intent)
			}
			if !result.RetrievalNeeded {
				t.Fatalf("memory-recall question must require retrieval; reason=%q", result.RetrievalReason)
			}
		})
	}
}

// Regression for GitHub #36 (dreaming F11): on turn 1 of a new session, asking
// about a stored fact from a prior session must retrieve memory regardless of
// phrasing or whether the intent classifier abstained/leaned task.
func TestSynthesizeTaskState_FirstTurnQuestionRetrievesAcrossPhrasings(t *testing.T) {
	budget := RetrievalBudget{Tokens: 2048, ComplexFactor: 1.5, LongConversationFactor: 0.5, LongConversationTurns: 4}
	actionLeaning := classify.TurnClassification{Classified: true, IntentActionMargin: classify.TurnIntentActionThreshold + 0.01}
	classifications := []struct {
		name string
		cl   classify.TurnClassification
	}{
		{"unclassified", classify.TurnClassification{}},
		{"action_leaning", actionLeaning},
		{"question_leaning", questionLeaningTurn},
	}
	phrasings := []string{
		"What time is our return flight to Geneva?",
		"Remind me, when does our flight depart back to Geneva?",
	}
	for _, phrasing := range phrasings {
		for _, tc := range classifications {
			t.Run(tc.name+"/"+phrasing, func(t *testing.T) {
				syn := SynthesizeTaskStateClassified(phrasing, 1, nil, tc.cl)
				if !syn.RetrievalNeeded {
					t.Fatalf("RetrievalNeeded = false on turn 1 for %q (%s), want true; intent=%q reason=%q", phrasing, tc.name, syn.Intent, syn.RetrievalReason)
				}
				strat := DecideRetrievalStrategy(syn, 1, budget)
				if strat.Strategy == "none" || strat.Budget <= 0 {
					t.Fatalf("DecideRetrievalStrategy = %+v, want non-none strategy with positive budget", strat)
				}
			})
		}
	}
}
