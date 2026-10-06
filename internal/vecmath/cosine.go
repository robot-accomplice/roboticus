// Package vecmath holds the vector arithmetic the retrieval layers share.
//
// WHY IT IS ITS OWN PACKAGE, since that is the whole point:
//
// Cosine similarity — the single most load-bearing arithmetic in a retrieval system — was written
// out seven times, in internal/llm, internal/agency, internal/agent/tools, internal/agent/memory,
// internal/agent/skills and twice in internal/db. Three of the copies were byte-identical.
//
// The comments on two of them named the reason: "kept package-local (stdlib-only) so the agency
// package needs no dependency on internal/llm". That reason is real — internal/llm is a heavy
// dependency and a semantic-search helper should not drag it in — and architecture_rules §6.3
// forbids the conclusion drawn from it: "Contributors MUST NOT preserve duplication merely because
// deleting it would require a broader refactor."
//
// The answer to "the shared code lives in a package I should not depend on" is to move the shared
// code, not to copy it. This package imports nothing but math, so depending on it costs any caller
// exactly what a local copy cost, and there is one implementation to fix when one is wrong.
package vecmath

import "math"

// CosineSimilarity returns the cosine of the angle between two float32 vectors, in float64.
//
// Mismatched lengths, empty input, and a zero-magnitude vector all return 0 rather than NaN: callers
// rank by this value, and a NaN silently sorts wrong rather than loudly failing.
//
// The zero check is on the PRODUCT of the norms, not on each norm separately. Two of the seven
// originals checked the norms individually, which divides by an underflowed denominator when one
// magnitude is very large and the other very small — both norms are non-zero, their product is not.
// Checking the denominator that is actually about to be divided by is the form that cannot do that.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		ai, bi := float64(a[i]), float64(b[i])
		dot += ai * bi
		normA += ai * ai
		normB += bi * bi
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}

// CosineSimilarityF64 is CosineSimilarity for vectors already in float64.
func CosineSimilarityF64(a, b []float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}
