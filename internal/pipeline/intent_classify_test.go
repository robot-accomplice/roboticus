package pipeline

import (
	"context"
	"kopos/internal/pipeline/classify"
	"testing"
)

// TestClassifyIntentSemanticFirst_AbstainIsChatNotAKeywordGuess pins KOP-428 B1.
//
// The keyword registry used to answer whenever the semantic classifier abstained. That made
// substring matching the classifier on every embedder-less turn and on every low-margin turn:
// "transfer 10 SOL to Bob" became financial_action because it contained "transfer", and that
// intent feeds the guards. The project rule is that word matching never decides a gating
// intent. So an abstain must stay an abstain: chat, zero confidence. The downstream stages
// treat zero confidence as "no intent signal" and leave the decision to the model.
func TestClassifyIntentSemanticFirst_AbstainIsChatNotAKeywordGuess(t *testing.T) {
	ctx := context.Background()

	// A nil semantic classifier = no embedder configured. A keyword guess here would
	// route a financial-sounding turn as financial_action with no semantic evidence.
	if intent, conf := ClassifyIntentSemanticFirst(ctx, nil, "transfer 10 SOL to Bob"); intent != classify.IntentChat || conf != 0 {
		t.Errorf("an abstain must return chat with zero confidence, got %q/%v", intent, conf)
	}

	// The slash-command check is structural (a leading "/"), not word matching, so it
	// still routes with no embedder.
	if intent, _ := ClassifyIntentSemanticFirst(ctx, nil, "/status"); intent != classify.IntentCommand {
		t.Errorf("a slash command must route as a command with no embedder: got %q", intent)
	}

	// An empty prompt must not reach any classifier.
	if intent, conf := ClassifyIntentSemanticFirst(ctx, nil, ""); intent != classify.IntentChat || conf != 0 {
		t.Errorf("empty prompt must classify as chat with no confidence, got %q/%v", intent, conf)
	}
}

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
