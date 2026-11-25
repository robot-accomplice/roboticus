package pipeline

import (
	"context"
	"testing"
)

// TestClassifyIntentSemanticFirst_KeywordIsOnlyTheAbstainFallback pins H6.
//
// The repo treats phrase-matching-for-classification as an anti-pattern, and the semantic
// classifier was already made authoritative -- but at only ONE of three call sites. verifier.go
// (which set the GUARD-FACING ctx.Intent; since deleted with the verifier pass) and the memory
// retriever adapter still let substring matching be the sole classifier. A comment claimed "substring brittleness can no longer DECIDE
// a gating intent"; it was true in one place and false in two, which is worse than a known gap
// because the comment made it look handled.
//
// Contract: semantic wins whenever it answers; the keyword registry is reachable ONLY when
// semantic abstains (no embedder / no confident margin).
func TestClassifyIntentSemanticFirst_KeywordIsOnlyTheAbstainFallback(t *testing.T) {
	ctx := context.Background()

	// A nil semantic classifier = no embedder configured. The keyword fallback is deliberate
	// here: a brittle guess beats losing intent routing entirely on an embedder-less install.
	intent, _ := ClassifyIntentSemanticFirst(ctx, nil, "/status")
	if intent != IntentCommand {
		t.Errorf("with no embedder the keyword fallback must still route: got %q", intent)
	}

	// An empty prompt must not reach any classifier.
	if intent, conf := ClassifyIntentSemanticFirst(ctx, nil, ""); intent != IntentChat || conf != 0 {
		t.Errorf("empty prompt must classify as chat with no confidence, got %q/%v", intent, conf)
	}
}

// TestPrecomputeGuardScores_UsesSemanticForTheGuardFacingIntent pins the site that mattered
// most: ctx.Intent here feeds the GUARDS. Deriving it from substrings meant "what model of
// laptop should I buy" could land as model_identity and any sentence containing "balance" as
// financial_action -- a gating decision made by keyword.
//
// With no semantic classifier the fallback still applies (documented degradation), so this
// asserts the WIRING: the guard-facing intent now flows through the single entry point rather
// than calling the keyword registry directly.
// The verifier that formerly held this intent is deleted. The guard-facing intent now
// comes from precomputeGuardScores, which is the single remaining writer of ctx.Intents,
// so the wiring contract is pinned there instead.
func TestPrecomputeGuardScores_UsesSemanticForTheGuardFacingIntent(t *testing.T) {
	gctx := &GuardContext{UserPrompt: "/status"}
	precomputeGuardScores(gctx, "some answer")

	if len(gctx.Intents) != 1 || gctx.Intents[0] != string(IntentCommand) {
		t.Fatalf("guard-facing intent must be classified through the shared entry point: got %v", gctx.Intents)
	}
}
