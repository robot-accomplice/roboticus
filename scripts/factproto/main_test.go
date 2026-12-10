package main

import "testing"

// The no-model control (C1) must keep stated sentences and drop fragments such as "Thanks!",
// or it indexes noise and its recall is not a fair floor for the model candidates.
func TestSentenceFactsKeepsStatementsDropsFragments(t *testing.T) {
	got := sentenceFacts("Thanks! Our hotel is the Savoy Palace in Funchal.\nOk")
	if len(got) != 1 || got[0].Sentence != "Our hotel is the Savoy Palace in Funchal" {
		t.Fatalf("got %+v", got)
	}
}
