package agency

import (
	"context"
	"math"
	"strings"
)

// agencyEmbedder is the narrow, consumer-declared seam the VaultProvider uses to
// upgrade its open-loop↔note matching from LEXICAL relevance to SEMANTIC
// relevance. It is deliberately tiny and stdlib-only: it embeds a single text
// into a vector. The agency package must NOT import internal/llm (that would
// risk an import cycle, the same reason vaultSearch / openLoopSource are
// consumer-declared ports), so the concrete embedder (an *llm.EmbeddingClient
// wrapper) is injected from the daemon layer, exactly like the skills
// RelevanceEmbedder adapter.
//
// A nil agencyEmbedder (no embedder available — embedder-less contexts or tests)
// makes the provider DEGRADE GRACEFULLY to the existing lexical-only matching:
// additive, never worse than today.
type agencyEmbedder interface {
	// Embed returns the embedding vector for text. An error or empty result
	// signals the text could not be embedded; the provider then falls back to
	// the lexical candidate set unranked rather than dropping it.
	Embed(ctx context.Context, text string) ([]float32, error)
}

// VaultSemanticSimilarityThreshold is the minimum cosine similarity between an
// open loop's embedding and a lexical-candidate note's embedding for that note
// to be PROPOSED under the semantic match. Below this floor the note is treated
// as incidental term overlap (a lexical false positive) and is NOT surfaced.
//
// CONSERVATIVE DEFAULT — NEEDS SOAK CALIBRATION. This mirrors the skills
// activation gate (skills.SkillActivationSimilarityThreshold = 0.62) and the
// pipeline guard floors, and it must be calibrated the same way: against the
// pinned, task-prefixed nomic-embed-text embedder, from an observed
// relevant/irrelevant cluster gap, via the contradiction-detection /
// adversarial-soak-calibration harness (see docs/architext/data/decisions.json
// "Embed nomic-embed-text in-distribution" and roadmap.json
// contradiction-detection-soak-calibration). Embedding models like
// nomic-embed-text carry a high baseline cosine (~0.5-0.7) between arbitrary
// texts, so an absolute threshold over-fires until calibrated. 0.62 is set just
// above that baseline band as a deliberately cautious starting point: it gates
// only a propose-only, read-only surfacing (never the model's answer), and on
// the embedder-less / fallback path it is not consulted at all. Recalibrate on a
// held-out loop/note corpus before treating this number as load-bearing.
const VaultSemanticSimilarityThreshold = 0.62

// rankedNote pairs a lexical-candidate note with its cosine similarity to the
// open loop, so the provider can sort by relevance and apply the threshold.
type rankedNote struct {
	note VaultNote
	sim  float64
}

// semanticRank ranks lexical-candidate notes for one open loop by embedding
// cosine similarity to the loop and returns only those at/above the calibrated
// threshold, strongest first, capped at limit.
//
// Degradation contract: the boolean second return reports whether the semantic
// rank could actually run. When the embedder is nil, the loop content is blank,
// or the loop embedding fails, decided is false and the caller keeps the lexical
// candidate order unchanged (graceful fallback). A note whose own embedding
// fails is dropped from the ranked set (it could not be confirmed semantically),
// which is the additive-not-worse stance: the semantic tier only ever removes
// incidental-overlap notes, it never invents matches.
func (p *VaultProvider) semanticRank(ctx context.Context, loopContent string, notes []VaultNote, limit int) (ranked []VaultNote, decided bool) {
	if p.embedder == nil {
		return nil, false
	}
	loopContent = strings.TrimSpace(loopContent)
	if loopContent == "" || len(notes) == 0 {
		return nil, false
	}

	loopVec, err := p.embedder.Embed(ctx, loopContent)
	if err != nil || len(loopVec) == 0 {
		return nil, false
	}

	cache := make(map[string][]float32, len(notes))
	scored := make([]rankedNote, 0, len(notes))
	for _, note := range notes {
		text := noteEmbedText(note)
		if text == "" {
			continue
		}
		vec, ok := cache[text]
		if !ok {
			vec, err = p.embedder.Embed(ctx, text)
			if err != nil || len(vec) == 0 {
				continue
			}
			cache[text] = vec
		}
		sim := cosineSimilarity(loopVec, vec)
		if sim < VaultSemanticSimilarityThreshold {
			continue
		}
		scored = append(scored, rankedNote{note: note, sim: sim})
	}

	// Strongest first; stable insertion sort keeps it stdlib-only and is fine for
	// the bounded candidate set (a handful of lexical pre-filter notes per loop).
	for i := 1; i < len(scored); i++ {
		for j := i; j > 0 && scored[j].sim > scored[j-1].sim; j-- {
			scored[j], scored[j-1] = scored[j-1], scored[j]
		}
	}

	out := make([]VaultNote, 0, len(scored))
	for _, s := range scored {
		if limit > 0 && len(out) >= limit {
			break
		}
		out = append(out, s.note)
	}
	return out, true
}

// noteEmbedText is the text embedded to represent a note semantically: its
// title plus snippet when present, falling back to the path. This is what the
// loop content is compared against (paraphrase-tolerant, not substring).
func noteEmbedText(note VaultNote) string {
	parts := make([]string, 0, 2)
	if t := strings.TrimSpace(note.Title); t != "" {
		parts = append(parts, t)
	}
	if s := strings.TrimSpace(note.Snippet); s != "" {
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return strings.TrimSpace(note.Path)
	}
	return strings.Join(parts, " ")
}

// cosineSimilarity computes cosine similarity between two equal-length vectors,
// returning 0 for mismatched or empty vectors. Kept package-local (stdlib-only)
// so the agency package needs no dependency on internal/llm; it mirrors
// llm.CosineSimilarity and the skills-package copy exactly.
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
