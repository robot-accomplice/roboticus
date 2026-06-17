// Package llm — compression.go holds the SmartCompress primitive that
// backs the pipeline's Rust-parity prompt-compression pass.
//
// Historically this file carried a `PromptCompressor` wrapper plus a
// separate `CompressWithTopicAwareness` topic-aware primitive plus an
// unused `CompressionStrategy` enum. The wrapper had zero production
// callers; the topic-aware primitive had zero callers; only SmartCompress
// was live (indirectly, through the dead wrapper). All three are gone as
// of v1.0.6 P2 — tracked under SYS-01-007 (unify compression ownership).
//
// The live compression entrypoints after v1.0.6 P2 are:
//
//   - llm.SmartCompress(text, targetRatio) — the entropy-based primitive
//     (Rust parity for `roboticus-llm::compression::PromptCompressor`)
//   - agent.CompressContextMessages(messages, targetRatio) — the
//     Rust-parity `compress_context` wrapper that preserves the last
//     user message and compresses each other message over ~200 chars
//     (Rust `compress_context` in `roboticus-agent/src/context.rs`)
//   - agent.ContextBuilder.compact — the message-level history-trim
//     ladder (StageVerbatim → StageSkeleton) that operates inside
//     ContextBuilder.BuildRequest for budget enforcement
//   - agent.PartitionByTopic / SummarizeTopicBlock — the Go-novelty
//     topic-aware condensation (used by ContextBuilder for off-topic
//     history)
//
// The three remaining owners have distinct responsibilities: the
// compressor is ratio-based and message-targeted; the history-trim
// ladder is message-level and budget-targeted; the topic summary is
// block-level and narrative-targeted. They do not overlap in scope.

package llm

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// stopWords is the canonical stop list matching Rust's compression.rs STOP_WORDS exactly.
// Rust parity: 78 words from is_stop_word() in compression.rs.
var stopWords = map[string]bool{
	// Rust line 1: verbs
	"the": true, "a": true, "an": true, "is": true, "are": true, "was": true,
	"were": true, "be": true, "been": true, "being": true, "have": true, "has": true, "had": true,
	// Rust line 2: modal verbs
	"do": true, "does": true, "did": true, "will": true, "would": true, "could": true,
	"should": true, "may": true, "might": true, "shall": true, "can": true,
	// Rust line 3: prepositions
	"to": true, "of": true, "in": true, "for": true, "on": true, "with": true,
	"at": true, "by": true, "from": true, "as": true, "into": true, "through": true,
	// Rust line 4: more prepositions and conjunctions
	"during": true, "before": true, "after": true, "above": true, "below": true,
	"between": true, "but": true, "and": true, "or": true, "nor": true, "not": true,
	// Rust line 5: quantifiers and determiners
	"so": true, "yet": true, "both": true, "either": true, "neither": true,
	"each": true, "every": true, "all": true, "any": true, "few": true, "more": true,
	// Rust line 6: more determiners and adverbs
	"most": true, "other": true, "some": true, "such": true, "no": true, "only": true,
	"own": true, "same": true, "than": true, "too": true, "very": true,
	// Rust line 7: adverbs and demonstratives
	"just": true, "also": true, "that": true, "this": true, "these": true,
	"those": true, "it": true, "its": true,
}

// isContentWord returns true for alphabetic tokens longer than 3 characters
// that are not stop words.
func isContentWord(token string) bool {
	if len(token) <= 3 {
		return false
	}
	for _, r := range token {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return !stopWords[strings.ToLower(token)]
}

// hasCodePunctuation checks if a token contains (){}=: characters.
func hasCodePunctuation(token string) bool {
	return strings.ContainsAny(token, "(){}=:")
}

// containsDigit checks if a token contains any digit.
func containsDigit(token string) bool {
	for _, r := range token {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// isCapitalized checks if the first rune is uppercase.
func isCapitalized(token string) bool {
	for _, r := range token {
		return unicode.IsUpper(r)
	}
	return false
}

// scoredToken holds a token with its original position and entropy score.
type scoredToken struct {
	token string
	index int
	score float64
}

// scoreToken computes the entropy-based importance score for a single token.
func scoreToken(token string, index, totalTokens int) float64 {
	score := 0.0
	lower := strings.ToLower(token)

	// Base score by token type.
	if isContentWord(token) {
		score += 3.0
	} else if stopWords[lower] {
		score += 0.5
	} else {
		score += 1.5
	}

	// Code punctuation bonus.
	if hasCodePunctuation(token) {
		score += 2.0
	}

	// Capitalised bonus.
	if isCapitalized(token) {
		score += 1.0
	}

	// Contains digit bonus.
	if containsDigit(token) {
		score += 1.5
	}

	// Position bias: first/last 10%.
	if totalTokens > 0 {
		threshold := float64(totalTokens) * 0.1
		if float64(index) < threshold || float64(totalTokens-1-index) < threshold {
			score += 1.0
		}
	}

	// Length-based info density: ln(len).max(0) * 0.5.
	if len(token) > 0 {
		lnLen := math.Log(float64(len(token)))
		if lnLen > 0 {
			score += lnLen * 0.5
		}
	}

	return score
}

// SmartCompress compresses text using entropy-based token scoring.
// targetRatio is clamped to [0.1, 1.0]. Tokens are scored by importance,
// top-N are kept, and original order is restored.
//
// Rust parity: `PromptCompressor::compress` in
// `crates/roboticus-llm/src/compression.rs`. The Go implementation
// matches the scoring formula and tokenization exactly; behavior
// diverges only in character handling (Go uses Unicode-aware
// strings.Fields / strings.ToLower whereas Rust uses ASCII-only
// `split_whitespace` / `to_ascii_lowercase`).
func SmartCompress(text string, targetRatio float64) string {
	// Clamp ratio.
	if targetRatio < 0.1 {
		targetRatio = 0.1
	}
	if targetRatio > 1.0 {
		targetRatio = 1.0
	}

	// Word-based tokenisation (split_whitespace parity).
	tokens := strings.Fields(text)
	if len(tokens) == 0 {
		return ""
	}

	keepCount := int(math.Ceil(float64(len(tokens)) * targetRatio))
	if keepCount >= len(tokens) {
		return text
	}
	if keepCount < 1 {
		keepCount = 1
	}

	// Score every token.
	scored := make([]scoredToken, len(tokens))
	for i, tok := range tokens {
		scored[i] = scoredToken{
			token: tok,
			index: i,
			score: scoreToken(tok, i, len(tokens)),
		}
	}

	// HARD KEEP load-bearing tokens (digits / IDs / paths) regardless of
	// targetRatio. A scoring bonus alone (containsDigit was only +1.5) can still
	// drop a bare scalar like "160" at a tight ratio while the noun it quantifies
	// survives, producing a plausible-but-wrong answer. We pull those tokens out
	// first, then fill the remaining budget from the scored pool. Hard keeps may
	// exceed keepCount — fidelity of observed scalars outranks the ratio target.
	kept := make([]scoredToken, 0, keepCount)
	pool := make([]scoredToken, 0, len(scored))
	for _, st := range scored {
		if IsLoadBearingToken(st.token) {
			kept = append(kept, st)
		} else {
			pool = append(pool, st)
		}
	}

	// Sort the remaining pool by score descending; fill the residual budget.
	sort.SliceStable(pool, func(a, b int) bool {
		return pool[a].score > pool[b].score
	})
	if residual := keepCount - len(kept); residual > 0 {
		if residual > len(pool) {
			residual = len(pool)
		}
		kept = append(kept, pool[:residual]...)
	}

	// Restore original order.
	sort.SliceStable(kept, func(a, b int) bool {
		return kept[a].index < kept[b].index
	})

	parts := make([]string, len(kept))
	for i, s := range kept {
		parts[i] = s.token
	}
	return strings.Join(parts, " ")
}
