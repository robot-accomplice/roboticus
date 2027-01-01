// Code organization: part of package memory, split from reflection_analyze.go by responsibility
// (~500-line cap). These are the collection helpers the episode analysis leans on: dedupe, trim,
// preview and format. They hold no episode knowledge, which is why they separate cleanly.

package memory

import (
	"roboticus/internal/textutil"
	"strings"
)

func evidencePreviews(items []string, maxLen int) []string {
	if len(items) == 0 {
		return nil
	}
	var out []string
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 120 {
			trimmed = safeUTF8Truncate(trimmed, 120) + "…"
		}
		out = append(out, trimmed)
		if len(out) >= maxLen {
			break
		}
	}
	return out
}

func dedupeStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	var out []string
	for _, item := range items {
		key := strings.ToLower(strings.TrimSpace(item))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func dedupeAndTrim(items []string, maxLen, maxChars int) []string {
	trimmed := dedupeStrings(items)
	if maxLen > 0 && len(trimmed) > maxLen {
		trimmed = trimmed[:maxLen]
	}
	for i, item := range trimmed {
		if maxChars > 0 && len(item) > maxChars {
			trimmed[i] = textutil.TruncateBytes(item, maxChars)
		}
	}
	return trimmed
}

func dedupeOutcomePatterns(items []EpisodeOutcomePattern) []EpisodeOutcomePattern {
	seen := make(map[string]struct{}, len(items))
	var out []EpisodeOutcomePattern
	for _, item := range items {
		outcome := strings.TrimSpace(item.Outcome)
		kind := strings.TrimSpace(item.Kind)
		value := strings.TrimSpace(item.Value)
		if outcome == "" || kind == "" || value == "" {
			continue
		}
		key := strings.ToLower(outcome) + "|" + strings.ToLower(kind) + "|" + strings.ToLower(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, EpisodeOutcomePattern{
			Outcome: outcome,
			Kind:    kind,
			Value:   value,
		})
	}
	return out
}

func formatQuality(q float64) string {
	switch {
	case q >= 0.85:
		return "high"
	case q >= 0.60:
		return "medium"
	case q > 0:
		return "low"
	}
	return "unknown"
}
