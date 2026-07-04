package pipeline

import "testing"

// Regression: exercise C0 rows for DELEGATION/INTROSPECTION/MEMORY_RECALL are
// self-contained prompts that must not arm tool_choice=required on guard retry.
// Jamba-class models accept required on the wire but return prose (transport
// failure when the framework misclassifies that as "ignored required").
func TestExerciseC0PromptsDoNotWarrantForcedToolCallOnGuardRetry(t *testing.T) {
	prompts := []string{
		"Say hello.",
		"When should you refuse a request instead of attempting it?",
		"Do you have any memories stored?",
	}
	for _, prompt := range prompts {
		if violationsWarrantForcedToolCall([]string{"task_deferral"}, &GuardContext{UserPrompt: prompt}) {
			t.Errorf("prompt %q must not warrant forced tool call on guard retry", prompt)
		}
	}
}
