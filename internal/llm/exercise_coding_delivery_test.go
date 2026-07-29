package llm

import (
	"strings"
	"testing"
)

// TestModelFacingPrompt_CodingDeliveryContract: the model-facing CODING prompt carries
// the inline-delivery contract (so an agent that would write to a file also inlines the
// code the grader reads), while the stored ExercisePrompt.Prompt — the matrix/rescore key
// — is left unchanged. Non-coding intents get no suffix.
func TestModelFacingPrompt_CodingDeliveryContract(t *testing.T) {
	coding := ExercisePrompt{Prompt: "Write a Go function `func Upper(s string) string`... Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.", Intent: IntentCoding}
	got := ModelFacingPrompt(coding)
	if !strings.Contains(got, "fenced ```go code block") {
		t.Fatalf("CODING model prompt missing delivery contract:\n%s", got)
	}
	if !strings.HasPrefix(got, coding.Prompt) {
		t.Fatal("delivery contract must be appended, not replace the task")
	}
	if coding.Prompt != "Write a Go function `func Upper(s string) string`... Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block." {
		t.Fatal("stored ExercisePrompt.Prompt (matrix/rescore key) must NOT be mutated")
	}
	for _, other := range []IntentClass{IntentConversation, IntentToolUse, IntentExecution} {
		if p := ModelFacingPrompt(ExercisePrompt{Prompt: "x", Intent: other}); p != "x" {
			t.Fatalf("non-coding intent %v got an unexpected suffix: %q", other, p)
		}
	}
}
