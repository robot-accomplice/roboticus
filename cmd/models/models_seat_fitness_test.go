package models

import (
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

func TestPrintModelComparisonRows_RendersRoleWeightedSeatFitness(t *testing.T) {
	rows := buildComparisonRows(llm.ExerciseReport{}, []db.ExerciseScorecardEntry{
		// Communicator specialist: strong dialogue/memory/delegation, weak coding.
		{Model: "local/comm-3b", IntentClass: "CONVERSATION", AvgQuality: 0.96, Count: 5},
		{Model: "local/comm-3b", IntentClass: "MEMORY_RECALL", AvgQuality: 0.91, Count: 5},
		{Model: "local/comm-3b", IntentClass: "DELEGATION", AvgQuality: 0.88, Count: 5},
		{Model: "local/comm-3b", IntentClass: "CODING", AvgQuality: 0.20, Count: 5},
		{Model: "local/comm-3b", IntentClass: "EXECUTION", AvgQuality: 0.50, Count: 5},
		// Coding/execution specialist: strong code/exec, weaker dialogue.
		{Model: "cloud/coder-pro", IntentClass: "CONVERSATION", AvgQuality: 0.70, Count: 5},
		{Model: "cloud/coder-pro", IntentClass: "MEMORY_RECALL", AvgQuality: 0.72, Count: 5},
		{Model: "cloud/coder-pro", IntentClass: "DELEGATION", AvgQuality: 0.74, Count: 5},
		{Model: "cloud/coder-pro", IntentClass: "CODING", AvgQuality: 0.98, Count: 5},
		{Model: "cloud/coder-pro", IntentClass: "EXECUTION", AvgQuality: 0.94, Count: 5},
	})

	out := captureStdout(t, func() {
		printModelComparisonRows("Model Comparison", rows, false, false)
	})

	for _, want := range []string{
		"Role-weighted seat fitness",
		"Communicator (CONV, MEMRC, DELEG)",
		"local/comm-3b",
		"92% (3/3)",
		"Specialist (CODE, EXEC)",
		"cloud/coder-pro",
		"96% (2/2)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("comparison output missing %q:\n%s", want, out)
		}
	}
}
