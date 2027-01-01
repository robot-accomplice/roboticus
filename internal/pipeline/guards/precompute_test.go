package guards

import (
	"testing"

	"roboticus/internal/pipeline/classify"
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
		UserPrompt: "who are you?",
	}
	precomputeGuardScores(ctx, "Hello there.")

	// Should have auto-classified intents.
	if len(ctx.Intents) == 0 {
		t.Error("intents should be populated")
	}

	// Should initialize SemanticScores map.
	if ctx.SemanticScores == nil {
		t.Fatal("SemanticScores should be initialized")
	}
}
