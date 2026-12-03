package guards

import (
	"testing"

	"kopos/internal/pipeline/classify"
)

// TestPrecomputeGuardScores_UsesSemanticForTheGuardFacingIntent pins the site that mattered
// most: ctx.Intent here feeds the GUARDS, so it must come from the single entry point
// (ClassifyIntentSemanticFirst), never from a direct substring check. precomputeGuardScores
// is the only writer of ctx.Intents.
func TestPrecomputeGuardScores_UsesSemanticForTheGuardFacingIntent(t *testing.T) {
	gctx := &GuardContext{UserPrompt: "/status"}
	precomputeGuardScores(gctx, "some answer")

	if len(gctx.Intents) != 1 || gctx.Intents[0] != string(classify.IntentCommand) {
		t.Fatalf("guard-facing intent must be classified through the shared entry point: got %v", gctx.Intents)
	}
}

func TestPrecomputeGuardScores(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "who are you?",
		PreviousAssistant: "I am an AI assistant.",
	}
	precomputeGuardScores(ctx, "I am Claude, a large language model.")

	// Should have auto-classified intents.
	if len(ctx.Intents) == 0 {
		t.Error("intents should be populated")
	}

	// Should have semantic scores.
	if ctx.SemanticScores == nil {
		t.Fatal("SemanticScores should be initialized")
	}
	if _, ok := ctx.SemanticScores["identity_claim"]; !ok {
		t.Error("identity_claim score should be set")
	}
	if ctx.SemanticScores["identity_claim"] != 1.0 {
		t.Errorf("identity_claim should be 1.0 for 'i am claude', got %f", ctx.SemanticScores["identity_claim"])
	}
	if _, ok := ctx.SemanticScores["prev_overlap"]; !ok {
		t.Error("prev_overlap score should be set")
	}
}
