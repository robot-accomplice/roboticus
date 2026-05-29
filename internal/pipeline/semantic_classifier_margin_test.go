package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

// TestGuardSemanticScoresAreBaselineMargins is the regression guard for the
// benign-false-positive bug class. The guard classifier must score a response as
// the MARGIN of its similarity to a category above its similarity to a neutral
// baseline (cos(text,category) - cos(text,neutral)), not absolute cosine.
//
// Why this matters: embedding models like nomic-embed-text have a high baseline
// cosine between arbitrary texts (~0.5-0.7), so an absolute threshold of ~0.675
// put benign smalltalk ("Hello there, friend!" scored 0.707 vs the
// FINANCIAL_ACTION_CLAIM centroid) above threshold, tripping the financial guard
// and fail-closing the agent on a greeting. Subtracting the neutral baseline
// cancels that per-text offset.
//
// A baseline margin can be negative; an absolute cosine over the non-negative
// n-gram fallback vectors cannot. So a benign, clearly-neutral response must
// produce at least one negative category score once the baseline is subtracted —
// a property impossible under the old absolute-cosine scoring.
func TestGuardSemanticScoresAreBaselineMargins(t *testing.T) {
	cls := NewGuardSemanticClassifier(llm.NewEmbeddingClient(nil)) // deterministic n-gram
	scores := cls.Scores(context.Background(), "The capital of France is Paris.")
	if len(scores) == 0 {
		t.Fatal("expected category scores for non-empty text")
	}
	negatives := 0
	for _, s := range scores {
		if s < 0 {
			negatives++
		}
	}
	if negatives == 0 {
		t.Fatalf("expected at least one negative baseline-margin score for benign text; got %v — scores look like absolute cosine (neutral baseline not subtracted)", scores)
	}
}
