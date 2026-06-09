package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

func TestTurnClassifier_MechanicsAndDirection(t *testing.T) {
	ctx := context.Background()
	// nil embedding client → zero margin so callers fall back to heuristics.
	if got := (&TurnClassifier{}).Classify(ctx, "anything").RequiresToolMargin; got != 0 {
		t.Fatalf("nil-ec classifier must return zero margin, got %v", got)
	}
	if got := NewTurnClassifier(nil).Classify(ctx, "anything").RequiresToolMargin; got != 0 {
		t.Fatalf("NewTurnClassifier(nil) must return zero margin, got %v", got)
	}

	// Deterministic n-gram embedder: verify mechanics (no panic, finite margins) and
	// direction. Absolute thresholds are calibrated by the embedder soak.
	tc := NewTurnClassifier(llm.NewEmbeddingClient(nil))
	toolTurn := tc.Classify(ctx, "what is the current status of your scheduled cron jobs?")
	selfTurn := tc.Classify(ctx, "explain the difference between a stack and a queue")
	if toolTurn.RequiresToolMargin <= selfTurn.RequiresToolMargin {
		t.Fatalf("tool-grounded margin (%v) must exceed self-contained margin (%v)",
			toolTurn.RequiresToolMargin, selfTurn.RequiresToolMargin)
	}
}

func TestRequiresToolGrounding_Threshold(t *testing.T) {
	if !(TurnClassification{RequiresToolMargin: TurnRequiresToolThreshold}).RequiresToolGrounding() {
		t.Fatal("margin at the threshold should be tool-grounded")
	}
	if !(TurnClassification{RequiresToolMargin: 0.05}).RequiresToolGrounding() {
		t.Fatal("clear tool-grounded margin should be detected")
	}
	if (TurnClassification{RequiresToolMargin: -0.01}).RequiresToolGrounding() {
		t.Fatal("self-contained (negative) margin must not be tool-grounded")
	}
	// Zero margin == classifier returned nothing (nil ec / blank text) → safe default
	// of NOT tool-grounded, so callers fall back to the existing heuristics.
	if (TurnClassification{}).RequiresToolGrounding() {
		t.Fatal("zero margin must not be tool-grounded (safe default)")
	}
}
