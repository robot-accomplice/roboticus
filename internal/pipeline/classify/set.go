package classify

import "roboticus/internal/llm"

// Set is the embedding client and the three classifiers built over it. Pipeline holds one
// Set instead of four fields (KOP-441). The zero Set is safe: every classifier method is
// nil-safe, so a Pipeline built without NewSet abstains instead of panicking.
type Set struct {
	Embeddings *llm.EmbeddingClient
	Guard      *GuardSemanticClassifier
	Intent     *SemanticIntentClassifier
	Turn       *TurnClassifier
}

// NewSet builds every classifier over ec. A nil ec yields classifiers that abstain.
func NewSet(ec *llm.EmbeddingClient) Set {
	return Set{
		Embeddings: ec,
		Guard:      NewGuardSemanticClassifier(ec),
		Intent:     NewSemanticIntentClassifier(ec),
		Turn:       NewTurnClassifier(ec),
	}
}
