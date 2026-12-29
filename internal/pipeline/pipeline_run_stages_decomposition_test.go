package pipeline

import "testing"

func TestShouldRecordTaskSynthesisPlan(t *testing.T) {
	subgoals := []string{"verify response"}
	if shouldRecordTaskSynthesisPlan("conversational", subgoals) {
		t.Fatalf("conversational turns must not write Executive State plans")
	}
	if shouldRecordTaskSynthesisPlan("task", nil) {
		t.Fatalf("turns without subgoals must not write Executive State plans")
	}
	if !shouldRecordTaskSynthesisPlan("task", subgoals) {
		t.Fatalf("task turns with subgoals must record Executive State plans")
	}
	if !shouldRecordTaskSynthesisPlan("question", subgoals) {
		t.Fatalf("question turns with subgoals must record Executive State plans")
	}
}
