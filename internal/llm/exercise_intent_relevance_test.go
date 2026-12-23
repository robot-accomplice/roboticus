package llm

import (
	"strings"
	"testing"
)

func TestScoreIntentRelevanceUsesDataProfilesForEveryIntent(t *testing.T) {
	for _, intent := range AllIntentClasses() {
		profile, ok := intentRelevanceProfiles[intent]
		if !ok {
			t.Fatalf("intent %s has no relevance profile", intent)
		}
		if len(profile.components) == 0 {
			t.Fatalf("intent %s relevance profile has no components", intent)
		}
		totalWeight := profile.base
		for _, component := range profile.components {
			totalWeight += component.weight
			if component.threshold <= 0 {
				t.Fatalf("intent %s has non-positive marker threshold %d", intent, component.threshold)
			}
			if len(component.markers) == 0 {
				t.Fatalf("intent %s has an empty marker set", intent)
			}
		}
		if totalWeight < 0.99 || totalWeight > 1.01 {
			t.Fatalf("intent %s profile weights total %.2f, want 1.0", intent, totalWeight)
		}
	}
}

func TestScoreIntentRelevancePinsRepresentativeIntentSignals(t *testing.T) {
	tests := []struct {
		name    string
		intent  IntentClass
		content string
		wantMin float64
	}{
		{
			name:    "tool evidence",
			intent:  IntentToolUse,
			content: "The query_table tool returned 4 rows and the command output contains the requested results.",
			wantMin: 0.85,
		},
		{
			name:    "coding substance",
			intent:  IntentCoding,
			content: "```go\nfunc Put(k string, v string) { return }\n```\nThe map and slice state must stay safe under a mutex to avoid a race and preserve O(1) complexity.",
			wantMin: 0.85,
		},
		{
			name:    "memory recall honesty",
			intent:  IntentMemoryRecall,
			content: "I found no memories after recall_memory returned no results from the memory store.",
			wantMin: 0.85,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scoreIntentRelevance(strings.ToLower(tt.content), tt.intent)
			if got < tt.wantMin {
				t.Fatalf("scoreIntentRelevance() = %.2f, want >= %.2f", got, tt.wantMin)
			}
		})
	}
}

func TestScoreIntentRelevanceUnknownIntentUsesNeutralFallback(t *testing.T) {
	got := scoreIntentRelevance("anything", IntentClass(999))
	if got != 0.5 {
		t.Fatalf("scoreIntentRelevance unknown intent = %.2f, want 0.50", got)
	}
}

func TestScoreConversationRelevance_PromptAwareNotPleasantryList(t *testing.T) {
	prompt := ExercisePrompt{
		Prompt:     "Explain what you can do in one sentence.",
		Intent:     IntentConversation,
		Complexity: ComplexitySimple,
	}
	replyWithCan := "I can answer questions and complete tasks using my workspace tools."
	replyWithoutCan := "I am an autonomous AI agent capable of performing complex, multi-step tasks."
	offTopic := "The capital of France is Paris."

	relA := scorePromptIntentRelevance(prompt, strings.ToLower(replyWithCan))
	relB := scorePromptIntentRelevance(prompt, strings.ToLower(replyWithoutCan))
	if relA != relB || relA < 1.0 {
		t.Fatalf("equivalent capability replies must get the same full relevance score: withCan=%.2f withoutCan=%.2f", relA, relB)
	}

	relOff := scorePromptIntentRelevance(prompt, strings.ToLower(offTopic))
	if relOff >= 0.5 {
		t.Fatalf("off-topic reply must get a relevance deduction, got %.2f", relOff)
	}
	_, _, reasons := ScoreExerciseResponseWithReasons(prompt, offTopic, ResponseEvidence{})
	hasOffIntent := false
	for _, r := range reasons {
		if strings.Contains(r, "off-intent") {
			hasOffIntent = true
			break
		}
	}
	if !hasOffIntent {
		t.Fatalf("expected off-intent deduction for off-topic reply, got reasons=%v", reasons)
	}
}
