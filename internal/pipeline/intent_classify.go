package pipeline

import (
	"context"
	"kopos/internal/pipeline/classify"

	"github.com/rs/zerolog/log"
)

// ClassifyIntentSemanticFirst is THE intent-classification entry point. Every caller goes
// through it.
//
// WHY one entry point: the guard-facing ctx.Intent, the memory retriever adapter and the
// subgoal typer once each classified on their own, and two of them let substring matching be
// the sole classifier. One entry point keeps the invariant in one place.
//
// There is no keyword fallback (KOP-428). When the semantic classifier abstains (no embedder,
// no centroids, or no category clears IntentSemanticMargin) the result is (IntentChat, 0).
// Zero confidence means "no intent signal": downstream stages leave the decision to the model.
// A keyword guess here made "transfer 10 SOL to Bob" a financial_action with no semantic
// evidence. The structural pre-filters inside Classify (a leading "/") still answer with no
// embedder.
func ClassifyIntentSemanticFirst(ctx context.Context, semantic *classify.SemanticIntentClassifier, prompt string) (classify.Intent, float64) {
	if prompt == "" {
		return classify.IntentChat, 0
	}
	// Classify is nil-safe: the pre-filters run before the receiver check.
	intent, conf := semantic.Classify(ctx, prompt)
	if conf <= 0 {
		// Rule 13: record the abstain so a missing intent can be traced to "no embedder"
		// or "low margin" rather than looking like a confident chat classification.
		log.Debug().Bool("embedder", semantic.HasEmbedder()).Int("prompt_len", len(prompt)).
			Msg("intent classification abstained; no intent signal")
		return classify.IntentChat, 0
	}
	return intent, conf
}
