// Code organization: part of package llm, split from router.go (~500-line cap).

package llm

import (
	"strings"
	"unicode/utf8"
)

type Complexity float64

// estimateComplexity uses heuristics on the request to estimate difficulty.
func estimateComplexity(req *Request) Complexity {
	var score float64

	// Factor 1: Message length (longer = more complex).
	totalChars := 0
	for _, m := range req.Messages {
		totalChars += utf8.RuneCountInString(m.Content)
	}
	switch {
	case totalChars > 10000:
		score += 0.3
	case totalChars > 3000:
		score += 0.2
	case totalChars > 500:
		score += 0.1
	}

	// Factor 2: Number of messages (more turns = more context to track).
	switch {
	case len(req.Messages) > 20:
		score += 0.2
	case len(req.Messages) > 8:
		score += 0.1
	}

	// Factor 3: Tool usage (tool calls require reasoning).
	if len(req.Tools) > 0 {
		score += 0.15
		if len(req.Tools) > 5 {
			score += 0.1
		}
	}

	// Factor 4: Content signals.
	lastMsg := ""
	if len(req.Messages) > 0 {
		lastMsg = strings.ToLower(req.Messages[len(req.Messages)-1].Content)
	}

	complexitySignals := []string{
		"analyze", "compare", "evaluate", "design", "architect",
		"implement", "refactor", "debug", "optimize", "explain why",
		"trade-off", "security", "performance",
	}
	for _, signal := range complexitySignals {
		if strings.Contains(lastMsg, signal) {
			score += 0.05
			break
		}
	}

	simpleSignals := []string{
		"hello", "hi", "thanks", "yes", "no", "ok",
		"what time", "what date", "how are you",
	}
	for _, signal := range simpleSignals {
		if strings.Contains(lastMsg, signal) && totalChars < 100 {
			score -= 0.2
			break
		}
	}

	// Clamp to [0, 1].
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	return Complexity(score)
}

// tierForComplexity maps a complexity score to a model tier.
func tierForComplexity(c Complexity) ModelTier {
	switch {
	case c >= 0.7:
		return TierFrontier
	case c >= 0.4:
		return TierLarge
	case c >= 0.2:
		return TierMedium
	default:
		return TierSmall
	}
}

func appendIfMissing(items []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return items
	}
	for _, existing := range items {
		if strings.TrimSpace(existing) == value {
			return items
		}
	}
	return append(items, value)
}
