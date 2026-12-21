package guards

import (
	"context"

	"kopos/internal/pipeline/classify"
)

// precomputeGuardScores runs lightweight pre-computation before the guard chain,
// populating the GuardContext with intent and embedding-backed semantic scores
// that active guards read.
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

	if ctx.SemanticScores == nil {
		ctx.SemanticScores = make(map[string]float64)
	}

	// Embedding-backed semantic category scores (CAPABILITY_DENIAL,
	// FINANCIAL_ACTION_CLAIM, COMPLETION_ASSERTION). Centroids are cached on
	// the classifier; only the response is embedded here.
	if ctx.semanticScorer != nil {
		for cat, score := range ctx.semanticScorer.Scores(context.Background(), content) {
			ctx.SemanticScores[cat] = score
		}
	}
}
