// Code organization: part of package llm, split from exercise_scoring.go
// (~500-line cap).

package llm

import (
	"roboticus/internal/textutil"
	"strings"
)

// scoreStructure evaluates response coherence: sentence structure, absence
// of degenerate output (repetition, gibberish).
func scoreStructure(lower string, length int) float64 {
	score := 0.5 // Base score for any non-empty response.

	// Bonus: contains sentence-ending punctuation (coherent prose).
	if strings.ContainsAny(lower, ".!?") {
		score += 0.2
	}

	// Bonus: contains multiple sentences (structured response).
	sentences := strings.Count(lower, ".") + strings.Count(lower, "!") + strings.Count(lower, "?")
	if sentences >= 2 {
		score += 0.15
	}

	// Penalty: excessive repetition (degenerate output).
	if length > 100 {
		// Check if any 20-char substring repeats 3+ times.
		chunk := lower
		if len(chunk) > 500 {
			chunk = textutil.TruncateBytes(chunk, 500)
		}
		for i := 0; i+20 < len(chunk); i += 20 {
			sub := chunk[i : i+20]
			if strings.Count(chunk, sub) >= 3 {
				score -= 0.3
				break
			}
		}
	}

	// Penalty: refusal to answer (common with smaller models).
	refusals := []string{"i cannot", "i can't", "i'm unable", "i don't have the ability",
		"as an ai", "as a language model", "i'm not able"}
	for _, r := range refusals {
		if strings.Contains(lower, r) {
			score -= 0.2
			break
		}
	}

	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	return score
}
