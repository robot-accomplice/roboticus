// Code organization: part of package memory, split from compaction.go (~500-line cap).
package memory

import (
	"math"
	"strings"
	"unicode/utf8"
)

func compressEntry(content string, maxChars int) string {
	text := strings.TrimSpace(content)

	// Strip markdown formatting artifacts.
	text = strings.ReplaceAll(text, "**", "")
	text = strings.ReplaceAll(text, "## ", "")
	text = strings.ReplaceAll(text, "### ", "")

	// Collapse multi-line entries to a single line joined by "; ".
	if strings.Contains(text, "\n") {
		lines := strings.Split(text, "\n")
		cleaned := lines[:0]
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if l != "" {
				cleaned = append(cleaned, l)
			}
		}
		text = strings.Join(cleaned, "; ")
	}

	// Strip leading bullet/list markers.
	text = strings.TrimPrefix(text, "- ")
	text = strings.TrimPrefix(text, "• ")

	// Strip metadata-bracket runs like "[episodic_memory | sim=0.85]"
	// anywhere in the string. We only strip bracket runs that look
	// like metadata — contain '|', "sim=", or "_memory" — so natural
	// square-bracket content ("[example]") survives.
	for {
		start := strings.Index(text, "[")
		if start < 0 {
			break
		}
		end := strings.Index(text[start:], "]")
		if end < 0 {
			break
		}
		inner := text[start+1 : start+end]
		if strings.Contains(inner, "|") ||
			strings.Contains(inner, "sim=") ||
			strings.Contains(inner, "_memory") {
			left := strings.TrimRight(text[:start], " ")
			right := strings.TrimLeft(text[start+end+1:], " ")
			text = left + right
			continue
		}
		break
	}

	// Truncate to max chars — rune-safe, not byte-safe, so multi-byte
	// characters are never split. Rust's byte-based truncation is
	// still correct because Rust strings are UTF-8 and `chars().take()`
	// does the right thing; Go's explicit rune counting is equivalent.
	if utf8.RuneCountInString(text) > maxChars {
		runes := []rune(text)
		truncated := runes[:maxChars]
		text = string(truncated)

		// Clean truncation — don't cut mid-word if there's a later
		// space past half the cap.
		if lastSpace := strings.LastIndex(text, " "); lastSpace > maxChars/2 {
			text = text[:lastSpace]
		}
		text += "..."
	}

	return text
}

// computePriority is the Rust-verbatim ranking formula.
//
// When relevance > 0.1, the formula weights relevance highest:
//
//	0.4*relevance + 0.3*importance_norm + 0.3*recency
//
// When relevance is at or below 0.1 (typical for ambient entries that
// were never ranked against a query), the formula falls back to a
// recency-dominant weighting:
//
//	0.2*importance_norm + 0.8*recency
//
// importance_norm is importance/10.0 clamped to [0,1]; recency is
// exp(-ln(2) * age_seconds / 3600), giving a 1-hour half-life.
func computePriority(e ContextEntry) float64 {
	importance := float64(e.Importance) / 10.0
	if importance < 0 {
		importance = 0
	}
	if importance > 1 {
		importance = 1
	}

	relevance := float64(e.Relevance)
	if relevance < 0 {
		relevance = 0
	}
	if relevance > 1 {
		relevance = 1
	}

	var recency float64
	if e.AgeSeconds == 0 {
		recency = 1.0
	} else {
		recency = math.Exp(-math.Ln2 * float64(e.AgeSeconds) / 3600.0)
	}

	if relevance > 0.1 {
		return 0.4*relevance + 0.3*importance + 0.3*recency
	}
	return 0.2*importance + 0.8*recency
}

// textOverlap computes Jaccard similarity on word trigrams. The exact
// measure Rust uses; identical algorithm, just expressed with maps
// instead of HashSets.
func textOverlap(a, b string) float64 {
	ta := wordTrigrams(a)
	tb := wordTrigrams(b)
	if len(ta) == 0 && len(tb) == 0 {
		return 1.0
	}

	intersect := 0
	for k := range ta {
		if _, ok := tb[k]; ok {
			intersect++
		}
	}
	union := len(ta) + len(tb) - intersect
	if union == 0 {
		return 0
	}
	return float64(intersect) / float64(union)
}

// wordTrigrams emits the lowercase three-word windows of text. Strings
// with fewer than three words emit their individual words as-is (Rust
// does the same) so single-word entries can still be compared against
// each other.
func wordTrigrams(text string) map[string]struct{} {
	out := make(map[string]struct{})
	words := strings.Fields(text)
	if len(words) < 3 {
		for _, w := range words {
			out[strings.ToLower(w)] = struct{}{}
		}
		return out
	}
	for i := 0; i+3 <= len(words); i++ {
		out[strings.ToLower(words[i]+" "+words[i+1]+" "+words[i+2])] = struct{}{}
	}
	return out
}

// sourceHeader maps a memory tier name to the section header that goes
// above the bulleted entries from that tier. The mapping matches Rust
// so the emitted text is stable across runtimes and the
// retriever/verifier can continue to recognize section headers without
// changes.
func sourceHeader(source string) string {
	switch source {
	case "working":
		return "[Working Memory]"
	case "ambient":
		return "[Recent Activity]"
	case "episodic", "semantic":
		return "[Relevant Memories]"
	case "procedural":
		return "[Skills]"
	case "relationship":
		return "[Relationships]"
	case "checkpoint":
		return "[Session Context]"
	case "hippocampus":
		return "[Storage]"
	case "topic_summary":
		return "[Earlier Topics]"
	default:
		return "[" + source + "]"
	}
}
