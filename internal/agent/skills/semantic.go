package skills

import (
	"context"
	"math"
	"strings"
)

// RelevanceEmbedder is the narrow seam the Matcher uses to upgrade lexical
// candidate selection to a SEMANTIC activation gate. It is deliberately tiny
// and stdlib-only: it embeds a single text into a vector. The skills package
// must NOT import internal/llm or internal/pipeline (that would create an
// import cycle, since those packages may reach skill matching), so the concrete
// embedder (an *llm.EmbeddingClient wrapper) is injected at construction from
// the daemon layer, where the embedding client is already wired.
//
// A nil RelevanceEmbedder (no embedder available — e.g. embedder-less contexts
// or tests) makes the Matcher DEGRADE GRACEFULLY to the lexical-only result.
type RelevanceEmbedder interface {
	// Embed returns the embedding vector for text. An error or empty result
	// signals the turn could not be embedded; the Matcher then falls back to
	// the lexical decision for that candidate rather than rejecting it.
	Embed(ctx context.Context, text string) ([]float32, error)
}

// SkillActivationSimilarityThreshold is the minimum cosine similarity between
// the turn embedding and a candidate skill's description embedding for the
// (already lexically-qualified) candidate to ACTIVATE under the semantic gate.
//
// CONSERVATIVE DEFAULT — NEEDS SOAK CALIBRATION. This is the activation analog
// of the guard floors in internal/pipeline/semantic_classifier.go, and it must
// be calibrated the same way: against the pinned, task-prefixed nomic-embed-text
// embedder, from an observed relevant/irrelevant cluster gap, via the
// contradiction-detection / adversarial-soak-calibration harness (see
// docs/architext/data/decisions.json — "Embed nomic-embed-text in-distribution"
// and the adversarial regression harness; roadmap.json
// contradiction-detection-soak-calibration). Embedding models like
// nomic-embed-text carry a high baseline cosine (~0.5-0.7) between arbitrary
// texts, so an absolute threshold over-fires until calibrated. 0.62 is set just
// above that baseline band as a deliberately cautious starting point: it is the
// floor that gates ACTIVATION only, never the model's answer, and on the
// embedder-less / fallback path it is not consulted at all. Recalibrate on a
// held-out turn/description corpus before treating this number as load-bearing.
const SkillActivationSimilarityThreshold = 0.62

// semanticallyRelevant reports whether a lexically-qualified candidate skill is
// SEMANTICALLY about the turn, by cosine similarity between the turn embedding
// and the skill's description embedding.
//
// Degradation contract: the boolean second return is the activation decision;
// the "decided" first return reports whether the semantic gate could actually
// run. When the embedder is nil, the turn or description is blank, or either
// embedding fails, decided is false and the caller keeps the lexical decision.
// This is what guarantees graceful fallback in embedder-less contexts.
func (sm *Matcher) semanticallyRelevant(ctx context.Context, skill *Skill, turn string) (decided bool, activate bool) {
	if sm.embedder == nil {
		return false, false
	}
	desc := strings.TrimSpace(skill.Manifest.Description)
	turn = strings.TrimSpace(turn)
	if desc == "" || turn == "" {
		return false, false
	}

	turnVec, err := sm.embedder.Embed(ctx, turn)
	if err != nil || len(turnVec) == 0 {
		return false, false
	}
	descVec, err := sm.skillDescriptionVector(ctx, skill, desc)
	if err != nil || len(descVec) == 0 {
		return false, false
	}

	sim := cosineSimilarity(turnVec, descVec)
	return true, sim >= SkillActivationSimilarityThreshold
}

// skillDescriptionVector returns the embedding of a skill's description,
// caching it keyed by description text so the static description is embedded at
// most once per matcher even though many turns are scored against it (the turn
// is the only per-call embedding). Mirrors the centroid caching rationale in
// the guard classifier.
func (sm *Matcher) skillDescriptionVector(ctx context.Context, skill *Skill, desc string) ([]float32, error) {
	if cached, ok := sm.descVecs[desc]; ok {
		return cached, nil
	}
	vec, err := sm.embedder.Embed(ctx, desc)
	if err != nil {
		return nil, err
	}
	if sm.descVecs == nil {
		sm.descVecs = make(map[string][]float32)
	}
	sm.descVecs[desc] = vec
	return vec, nil
}

// cosineSimilarity computes cosine similarity between two equal-length vectors,
// returning 0 for mismatched or empty vectors. Kept package-local (stdlib-only)
// so the skills package needs no dependency on internal/llm; it mirrors
// llm.CosineSimilarity exactly (the daemon embedder adapter is free to use the
// llm version when it wants pre-computed scores).
func cosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		normA += float64(a[i]) * float64(a[i])
		normB += float64(b[i]) * float64(b[i])
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}
