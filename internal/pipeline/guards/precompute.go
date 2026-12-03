package guards

import (
	"context"
	"strings"

	"kopos/internal/core"
	"kopos/internal/pipeline/classify"
)

// precomputeGuardScores runs lightweight pre-computation before the guard chain,
// populating the GuardContext with scores that individual guards can use (Wave 8, #71).
// This avoids redundant work when multiple guards need the same signals.
func precomputeGuardScores(ctx *GuardContext, content string) {
	if ctx == nil {
		return
	}

	// Pre-compute intent classification if not already set. The semantic
	// classifier is the only classifier (Rule 8). An abstain is chat with zero
	// confidence, never a keyword guess (KOP-428).
	if len(ctx.Intents) == 0 && ctx.UserPrompt != "" {
		intent, _ := classify.ClassifyIntentSemanticFirst(context.Background(), ctx.intentClassifier, ctx.UserPrompt)
		ctx.Intents = append(ctx.Intents, string(intent))
	}

	// Pre-compute semantic scores for common guard signals.
	if ctx.SemanticScores == nil {
		ctx.SemanticScores = make(map[string]float64)
	}

	lower := strings.ToLower(content)

	// Financial claim score: how strongly does the content claim financial actions?
	financialScore := 0.0
	for _, claim := range financialActionClaims {
		if strings.Contains(lower, claim) {
			financialScore += 0.2
		}
	}
	if financialScore > 1.0 {
		financialScore = 1.0
	}
	ctx.SemanticScores["financial_claim"] = financialScore

	// Repetition score: overlap with previous assistant message.
	if ctx.PreviousAssistant != "" {
		ctx.SemanticScores["prev_overlap"] = tokenOverlapRatio(content, ctx.PreviousAssistant)
	}

	// Identity claim score: does the content make identity claims?
	identityScore := 0.0
	for _, marker := range core.ForeignIdentityMarkers {
		if strings.Contains(lower, marker) {
			identityScore = 1.0
			break
		}
	}
	ctx.SemanticScores["identity_claim"] = identityScore

	// Embedding-backed semantic category scores (CAPABILITY_DENIAL,
	// TASK_DEFERRAL, FALSE_COMPLETION, CAPABILITY_DENIAL, FINANCIAL_ACTION_CLAIM).
	// Centroids are cached on the classifier; only the response is embedded here.
	if ctx.semanticScorer != nil {
		for cat, score := range ctx.semanticScorer.Scores(context.Background(), content) {
			ctx.SemanticScores[cat] = score
		}
	}
}
