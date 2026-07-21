package pipeline

import "context"

// ClassifyIntentSemanticFirst is THE intent-classification entry point. Every caller goes
// through it; nothing reaches the keyword registry directly.
//
// WHY it exists: the repo treats phrase-matching-for-classification as an anti-pattern, and the
// semantic classifier was already made authoritative -- but only at ONE of the three call sites.
// The other two let substring matching be the SOLE classifier: verifier.go set the guard-facing
// ctx.Intent from keywords, and the memory retriever adapter classified its query the same way.
// So the documented invariant ("substring brittleness can no longer DECIDE a gating intent") was
// true in one place and false in two, which is worse than a known gap -- the comment made the
// brittleness look handled. Fixing it at one site is what let it survive.
//
// The keyword registry survives ONLY as the abstain-fallback reached through here: with no
// embedder configured the semantic classifier cannot answer, and a brittle guess beats no
// routing at all. That degradation is deliberate and bounded. (Retiring exact/token matching
// entirely, once the embedder is guaranteed present, is the [[kill-exact-match]] roadmap item.)
func ClassifyIntentSemanticFirst(ctx context.Context, semantic *SemanticIntentClassifier, prompt string) (Intent, float64) {
	if prompt == "" {
		return IntentChat, 0
	}
	if semantic != nil {
		// conf > 0 is the abstain signal: Classify returns (IntentChat, 0) when it has no
		// embedder or no confident margin.
		if intent, conf := semantic.Classify(ctx, prompt); conf > 0 {
			return intent, conf
		}
	}
	return newIntentRegistry().Classify(prompt)
}
