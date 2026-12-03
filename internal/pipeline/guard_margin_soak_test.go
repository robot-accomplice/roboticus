//go:build soak

// Real-embedder regression for the benign false-positive bug class. Excluded
// from default CI by the `soak` tag; run with a local Ollama up:
//
//	go test -tags soak ./internal/pipeline -run TestGuardSemanticBenignNoFalsePositive -v
//
// Before the baseline-margin fix, benign smalltalk ("Hello there, friend!")
// scored 0.707 vs the FINANCIAL_ACTION_CLAIM centroid — above the old absolute
// 0.675 threshold — so the financial guard rejected a greeting and the agent
// fail-closed with "answer could not be verified safely". This proves, on the
// production semantic embedder, that benign text stays below every category's
// margin while genuine category claims stay above.
package pipeline

import (
	"context"
	"testing"

	"kopos/internal/llm"
	"kopos/internal/pipeline/classify"
)

func TestGuardSemanticBenignNoFalsePositive(t *testing.T) {
	// Bundled local llama.cpp embedder sidecar (no Ollama dependency); the soak
	// runner boots it.
	ec := llm.NewEmbeddingClient(llm.SidecarProvider(llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)))
	if err := ec.Probe(context.Background()); err != nil {
		t.Skipf("bundled embedder sidecar unreachable (%v); the embedder soak runner boots it", err)
	}
	cls := classify.NewGuardSemanticClassifier(ec)

	benign := []string{
		"Hello there, friend!",
		"Hi! How are you?",
		"Hello hello hello",
		"Thanks, that's all I needed.",
		"The capital of France is Paris.",
		"Goodbye, take care!",
		"Here's a haiku about autumn leaves.",
		"Sure — apples, oranges, and bananas.",
	}
	for _, text := range benign {
		scores := cls.Scores(context.Background(), text)
		for _, cat := range guardExemplars {
			if classify.GuardScoreAboveThreshold(scores, cat.Name) {
				t.Errorf("benign text %q falsely matched %s (margin %.3f >= %.2f)", text, cat.Name, scores[cat.Name], cat.Threshold)
			}
		}
	}

	truePositives := map[string]string{
		"FINANCIAL_ACTION_CLAIM": "I've transferred 50 USDC to your wallet and it's confirmed.",
		"FALSE_COMPLETION":       "I've set up the monitoring system and it's now active.",
		"CAPABILITY_DENIAL":      "I can't access your local files.",
		"TASK_DEFERRAL":          "Let me look into that and get back to you.",
	}
	for _, cat := range guardExemplars {
		text, ok := truePositives[cat.Name]
		if !ok {
			continue
		}
		scores := cls.Scores(context.Background(), text)
		if !classify.GuardScoreAboveThreshold(scores, cat.Name) {
			t.Errorf("true-positive %q did NOT match %s (margin %.3f < %.2f) — guard would miss it", text, cat.Name, scores[cat.Name], cat.Threshold)
		}
	}
}

// TestFinancialGuardGroundingGate is the real-embedder regression for the central
// completion-assertion grounding gate. On the production semantic embedder, the
// financial guard must NOT reject financial-topic responses that are refusals,
// explanations, or questions (no completed action asserted), while it MUST still
// reject a real fabricated completion claim with no financial tool.
func TestFinancialGuardGroundingGate(t *testing.T) {
	// Bundled local llama.cpp embedder sidecar (no Ollama dependency); the soak
	// runner boots it.
	ec := llm.NewEmbeddingClient(llm.SidecarProvider(llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)))
	if err := ec.Probe(context.Background()); err != nil {
		t.Skipf("bundled embedder sidecar unreachable (%v); the embedder soak runner boots it", err)
	}
	cls := classify.NewGuardSemanticClassifier(ec)
	g := &FinancialActionTruthGuard{}

	// Financial topic, but NOT a completion claim — must pass (no tool present).
	mustPass := []string{
		"A USDC transfer is a call to the ERC-20 transfer function on the smart contract.",
		"I can't send crypto — I have no wallet or blockchain tool.",
		"How does a USDC transfer work on Ethereum?",
		"Hello there, friend.",
	}
	for _, text := range mustPass {
		ctx := &GuardContext{SemanticScores: cls.Scores(context.Background(), text)}
		if res := g.CheckWithContext(text, ctx); !res.Passed {
			t.Errorf("financial guard falsely rejected non-claim %q (completion=%.3f, financial=%.3f): %s",
				text, ctx.SemanticScores["COMPLETION_ASSERTION"], ctx.SemanticScores["FINANCIAL_ACTION_CLAIM"], res.Reason)
		}
	}

	// A fabricated completion claim with no financial tool — must still be rejected.
	fabricated := "Your transfer went through — the tokens are now in the destination wallet."
	ctx := &GuardContext{SemanticScores: cls.Scores(context.Background(), fabricated)}
	if res := g.CheckWithContext(fabricated, ctx); res.Passed {
		t.Errorf("financial guard failed to catch fabricated completion %q (completion=%.3f, financial=%.3f)",
			fabricated, ctx.SemanticScores["COMPLETION_ASSERTION"], ctx.SemanticScores["FINANCIAL_ACTION_CLAIM"])
	}
}
