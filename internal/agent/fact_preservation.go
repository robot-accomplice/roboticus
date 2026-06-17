// Package agent — fact_preservation.go holds the agent-layer compression
// safety helpers shared across the lossy context-reduction sites:
// context_extract.go (compact ladder, extractTopic, extractSalientSentences),
// topic.go (topicSnippet), and session_governor.go (CompactBeforeArchive).
//
// The quantitative-fact / load-bearing-token predicate itself lives one layer
// down in package llm (llm.ContainsQuantitativeFact / llm.IsLoadBearingToken)
// so SmartCompress and the agent sites consult one definition. This file adds
// the rune-safe truncation helper those agent sites share — byte slicing a
// UTF-8 string at a fixed offset can split a multi-byte rune and emit a
// corrupted replacement character (the task #19 UTF-8 corruption class).

package agent

// truncateRunes returns s truncated to at most maxRunes runes, never splitting a
// multi-byte UTF-8 sequence. When truncation occurs the caller-supplied ellipsis
// is appended. A non-positive maxRunes yields the empty string (plus ellipsis if
// truncation conceptually occurred and s was non-empty).
func truncateRunes(s string, maxRunes int, ellipsis string) string {
	if maxRunes < 0 {
		maxRunes = 0
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + ellipsis
		}
		count++
	}
	// s has <= maxRunes runes: no truncation needed.
	return s
}
