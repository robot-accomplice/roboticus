package compaction

import (
	"strings"
	"unicode"

	"roboticus/internal/llm"
)

const defaultUserVerbatimMaxRunes = 240

var userConstraintMarkers = []string{
	"must ", "never ", "don't ", "do not ", "cannot ", "can't ",
	"always ", "only ", "without ", "instead", "prefer ", "require",
	"avoid ", "call that ", "keep ", "make sure ",
}

// compactLongUserContent compresses a long older user message (> UserVerbatimMaxRunes)
// while preserving the opening ask and every sentence that carries a quantitative fact,
// backticked identifier, mid-sentence proper noun, or explicit constraint/directive.
// Pure framing/narrative sentences are dropped.
func compactLongUserContent(content string) string {
	spans := splitSpans(content)
	if len(spans) <= 1 {
		return content
	}
	kept := make([]string, 0, len(spans))
	for i, s := range spans {
		if i == 0 || isLoadBearingUserSentence(s) {
			kept = append(kept, s)
		}
	}
	if len(kept) == 0 {
		return spans[0]
	}
	return strings.Join(kept, " ")
}

func isLoadBearingUserSentence(sentence string) bool {
	if llm.ContainsQuantitativeFact(sentence) {
		return true
	}
	if strings.Contains(sentence, "`") {
		return true
	}
	lower := " " + strings.ToLower(sentence) + " "
	for _, marker := range userConstraintMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return hasMidSentenceProperNoun(sentence)
}

func hasMidSentenceProperNoun(sentence string) bool {
	fields := strings.Fields(sentence)
	if len(fields) < 2 {
		return false
	}
	for _, tok := range fields[1:] {
		clean := strings.TrimLeft(tok, "\"'([{")
		if clean == "" || clean == "I" || strings.HasPrefix(clean, "I'") {
			continue
		}
		r := []rune(clean)[0]
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// deduplicateAssistantEchoes walks compacted messages newest-to-oldest and drops
// older assistant sentences whose load-bearing tokens are already 100% covered by
// a newer message in the same digest. Sentences carrying any uncovered load-bearing
// token are retained verbatim. User messages and tool-call messages are never touched.
func deduplicateAssistantEchoes(msgs []llm.Message) []llm.Message {
	if len(msgs) < 2 {
		return msgs
	}
	covered := make(map[string]bool)
	recordTokens := func(content string) {
		for _, tok := range strings.Fields(content) {
			if llm.IsLoadBearingToken(tok) {
				covered[tok] = true
			}
		}
	}

	out := make([]llm.Message, len(msgs))
	keep := make([]bool, len(msgs))

	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != "assistant" || len(m.ToolCalls) > 0 || strings.TrimSpace(m.Content) == "" {
			out[i] = m
			keep[i] = true
			recordTokens(m.Content)
			continue
		}
		spans := splitSpans(m.Content)
		if len(spans) == 0 {
			out[i] = m
			keep[i] = true
			continue
		}
		var kept []string
		for _, sp := range spans {
			var lb []string
			for _, tok := range strings.Fields(sp) {
				if llm.IsLoadBearingToken(tok) {
					lb = append(lb, tok)
				}
			}
			// Drop pure echo sentences whose load-bearing facts are all already covered
			// by a newer message. Non-load-bearing sentences (if any survived) stay.
			if len(lb) > 0 && allTokensCovered(lb, covered) {
				continue
			}
			kept = append(kept, sp)
		}
		if len(kept) == 0 {
			continue
		}
		nm := m
		nm.Content = strings.Join(kept, " ")
		out[i] = nm
		keep[i] = true
		recordTokens(nm.Content)
	}

	result := make([]llm.Message, 0, len(msgs))
	for i := range msgs {
		if keep[i] {
			result = append(result, out[i])
		}
	}
	return result
}

func allTokensCovered(tokens []string, covered map[string]bool) bool {
	for _, tok := range tokens {
		if !covered[tok] {
			return false
		}
	}
	return true
}
