// Package llm — fact_preservation.go is the single source of truth for the
// "load-bearing token" predicate consulted by every lossy compression site
// (llm.SmartCompress here, plus the agent-layer history-trim ladder, salient-
// sentence extraction, topic snippets, and pre-archive compaction).
//
// Defect class (answer-fidelity COMPRESSION group): lossy context reduction
// drops a load-bearing scalar — a count ("160 markdown files"), an identifier,
// or a path — while the surrounding prose survives, so the model later
// confabulates a plausible-but-wrong number. The fix is systemic: a quantitative
// token is HARD-KEPT regardless of compression ratio, never merely up-weighted
// by a scoring bonus that a tighter ratio can still drop.

package llm

import "unicode"

// IsLoadBearingToken reports whether a single whitespace-delimited token carries
// a scalar fact that must survive compression verbatim: a digit (counts, IDs,
// quantities, versions) or a path/identifier shape (contains '/' or '\\').
//
// This is the HARD-KEEP predicate. Compression sites keep every token for which
// this returns true first, then fill any remaining budget from the scored pool.
// A token like "160" or "docs/contributing.md" is never elastic material.
func IsLoadBearingToken(token string) bool {
	if token == "" {
		return false
	}
	if containsDigit(token) {
		return true
	}
	// Path / file-reference shapes carry load-bearing identifiers even when
	// they contain no digit (e.g. "internal/agent/topic.go", "C:\\Users").
	for _, r := range token {
		if r == '/' || r == '\\' {
			return true
		}
	}
	return false
}

// ContainsQuantitativeFact reports whether a span of text (sentence, message, or
// snippet) contains at least one load-bearing token. Sentence-level and
// message-level compression sites use this to hard-keep any unit that quantifies
// or identifies something, rather than scoring it and risking a drop.
func ContainsQuantitativeFact(text string) bool {
	for _, tok := range splitFields(text) {
		if IsLoadBearingToken(tok) {
			return true
		}
	}
	return false
}

// splitFields splits on Unicode whitespace without pulling in the strings
// package import solely for one call site; mirrors strings.Fields semantics.
func splitFields(text string) []string {
	var fields []string
	start := -1
	for i, r := range text {
		if unicode.IsSpace(r) {
			if start >= 0 {
				fields = append(fields, text[start:i])
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		fields = append(fields, text[start:])
	}
	return fields
}
