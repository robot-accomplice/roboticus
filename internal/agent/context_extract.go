// Code organization: part of package agent, split from context.go (~500-line cap).
package agent

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"roboticus/internal/llm"
)

// compact applies the compaction stage to a message.
func (cb *ContextBuilder) compact(m llm.Message, stage CompactionStage) string {
	// Empty content stays empty at every stage (KOP-398). A tool-call-only assistant message
	// otherwise became "[assistant message]" at StageSkeleton, so a stage change inside a turn
	// put new bytes into an old message and broke the prompt prefix cache.
	if m.Content == "" {
		return ""
	}
	switch stage {
	case StageVerbatim:
		return m.Content

	case StageSelectiveTrim:
		// Drop pure social filler (short, no substance).
		if isSocialFiller(m.Content) && m.Role != "system" {
			return ""
		}
		return m.Content

	case StageSemanticCompress:
		// Tool outputs are observed evidence, not elastic prose: a role:"tool"
		// message carrying "160 markdown files" must not be skeletonized into a
		// first-sentence fragment that drops the count. Treat tool like system.
		if m.Role == "system" || m.Role == "tool" || len(m.Content) < 100 {
			return m.Content
		}
		return extractSalientSentences(m.Content)

	case StageTopicExtract:
		if m.Role == "system" || m.Role == "tool" {
			return m.Content
		}
		return extractTopic(m.Content)

	case StageSkeleton:
		if m.Role == "system" || m.Role == "tool" {
			return m.Content
		}
		return fmt.Sprintf("[%s message]", m.Role)
	}
	return m.Content
}

// renderChunk materializes one conversation chunk at the given compaction stage and returns it
// with its estimated token cost. The latest user chunk is rendered verbatim (never compacted) and
// tagged ContextKindCurrentUser. It is a named helper rather than an inline loop because the
// latest user chunk's cost must be computed BEFORE the selection walk in order to reserve it, and
// two independent renderings of the same chunk would be two answers to one question.
func (cb *ContextBuilder) renderChunk(chunk conversationChunk, idx, latestUserChunkIdx int, stage CompactionStage) ([]llm.Message, int) {
	messages := make([]llm.Message, 0, len(chunk.Messages))
	tokens := 0
	latestAssistantInChunk := -1
	if idx >= latestUserChunkIdx {
		for i := len(chunk.Messages) - 1; i >= 0; i-- {
			if chunk.Messages[i].Role == "assistant" {
				latestAssistantInChunk = i
				break
			}
		}
	}
	for msgIdx, m := range chunk.Messages {
		isLatestUser := idx == latestUserChunkIdx && m.Role == "user"
		content := cb.compact(m, stage)
		if isLatestUser {
			content = m.Content
		}
		if strings.TrimSpace(content) == "" && len(m.ToolCalls) == 0 && m.ToolCallID == "" {
			continue
		}
		contextKind := llm.ContextKindHistory
		if isLatestUser {
			contextKind = llm.ContextKindCurrentUser
		}
		reasoning := ""
		if m.Role == "assistant" && msgIdx == latestAssistantInChunk {
			reasoning = m.ReasoningContent
		}
		messages = append(messages, llm.Message{
			Role:             m.Role,
			Content:          content,
			ContentParts:     m.ContentParts,
			ReasoningContent: reasoning,
			ToolCalls:        m.ToolCalls,
			ToolCallID:       m.ToolCallID,
			Name:             m.Name,
			Metadata:         m.Metadata,
			ContextKind:      contextKind,
			// The executor's typed verdict travels with the message. It is dropped from the
			// provider payload anyway (both fields are json:"-"), but the assembled list is
			// read in-process, by the result stub (toolResultStub), which must say whether a
			// step succeeded, and rebuilding a message without them silently answered "no
			// failure" for every tool result on the request.
			ToolFailed: m.ToolFailed,
			ToolStatus: m.ToolStatus,
			// The prompt ledger tells session messages from builder additions by this position.
			SessionSeq: m.SessionSeq,
		})
		tokens += cb.estimateTokens(content)
	}
	return messages, tokens
}

// estimateTokens gives a rough token count based on character length.
func (cb *ContextBuilder) estimateTokens(text string) int {
	cpt := cb.charsPerToken()
	return (len(text) + cpt - 1) / cpt
}

// charsPerToken is the estimator ratio, with the default applied when the config sets none.
func (cb *ContextBuilder) charsPerToken() int {
	if cb.config.CharsPerToken <= 0 {
		return defaultCharsPerToken
	}
	return cb.config.CharsPerToken
}

// isSocialFiller returns true for short, non-substantive messages.
func isSocialFiller(content string) bool {
	if len(content) >= 40 {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(content))
	fillers := []string{"hello", "hi", "hey", "thanks", "thank you", "ok", "okay", "got it", "sure", "yes", "no", "ack", "np"}
	return slices.Contains(fillers, lower)
}

// topicExtractCap is the rune cap applied when reducing a message to its topic.
const topicExtractCap = 120

// extractTopic returns the first sentence, capped at topicExtractCap runes.
// Truncation is rune-safe (no multi-byte UTF-8 split). If the content carries a
// quantitative fact (count / ID / path), the whole content is preserved verbatim
// rather than reduced to a sentence that could drop the scalar.
func extractTopic(content string) string {
	if llm.ContainsQuantitativeFact(content) {
		return content
	}
	// Find first sentence end within the rune cap (byte index i is a rune
	// boundary at '.'/'!'/'?'). Past the cap we stop and rune-safe truncate.
	runes := 0
	for i, r := range content {
		if runes >= topicExtractCap {
			break
		}
		runes++
		if r == '.' || r == '!' || r == '?' {
			if i+1 < len(content) && content[i+1] == ' ' {
				return content[:i+1]
			}
		}
	}
	return truncateRunes(content, topicExtractCap, "...")
}

// countNonSystem counts messages that aren't system messages.
func countNonSystem(msgs []llm.Message) int {
	count := 0
	for _, m := range msgs {
		if m.Role != "system" {
			count++
		}
	}
	return count
}

func chunkContainsLatestUser(chunk conversationChunk) bool {
	for _, msg := range chunk.Messages {
		if msg.Role == "user" {
			return true
		}
	}
	return false
}

type scoredSentence struct {
	text  string
	score float64
	index int
}

// extractSalientSentences preserves the most informative sentences while reducing content length.
// Uses an entropy-inspired scoring approach: sentences with more unique/rare words score higher.
func extractSalientSentences(content string) string {
	sentences := splitSentences(content)
	if len(sentences) <= 2 {
		return content
	}

	targetLen := len(content) / 2
	ranked := scoreSentencesBySalience(sentences)
	selected := selectSalientSentences(ranked, targetLen)

	var b strings.Builder
	for i, s := range selected {
		b.WriteString(s.text)
		if i < len(selected)-1 {
			b.WriteString(" ")
		}
	}
	return b.String()
}

func scoreSentencesBySalience(sentences []string) []scoredSentence {
	wordFreq, totalWords := countSentenceWords(sentences)
	var ranked []scoredSentence
	for i, s := range sentences {
		words := strings.Fields(strings.ToLower(s))
		if len(words) == 0 {
			continue
		}
		ranked = append(ranked, scoredSentence{
			text:  s,
			score: sentenceSalienceScore(s, words, i, len(sentences), wordFreq, totalWords),
			index: i,
		})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		return ranked[i].score > ranked[j].score
	})
	return ranked
}

func countSentenceWords(sentences []string) (map[string]int, int) {
	wordFreq := make(map[string]int)
	totalWords := 0
	for _, s := range sentences {
		for _, w := range strings.Fields(strings.ToLower(s)) {
			wordFreq[w]++
			totalWords++
		}
	}
	return wordFreq, totalWords
}

func sentenceSalienceScore(s string, words []string, idx, totalSentences int, wordFreq map[string]int, totalWords int) float64 {
	// Score = average per-word rarity (inverse term frequency within this
	// text — there is no corpus, so this is NOT true IDF).
	var raritySum float64
	for _, w := range words {
		if freq := float64(wordFreq[w]) / float64(totalWords); freq > 0 {
			raritySum += 1.0 / freq
		}
	}
	avgRarity := raritySum / float64(len(words))

	// Bonus for first and last sentences (context framing).
	positionalBonus := 1.0
	switch idx {
	case 0:
		positionalBonus = 1.5
	case totalSentences - 1:
		positionalBonus = 1.3
	}

	// Bonus for sentences with code, numbers, or structured content.
	if strings.ContainsAny(s, "(){}[]`=<>") || containsNumber(s) {
		positionalBonus *= 1.2
	}
	return avgRarity * positionalBonus
}

func selectSalientSentences(ranked []scoredSentence, targetLen int) []scoredSentence {
	// HARD KEEP any sentence carrying a quantitative fact (count / ID / path):
	// dropping "found 160 markdown files" leaves the model to confabulate the
	// number. These are selected unconditionally — the *1.2 score bonus above is
	// not enough, because a tight target length can still evict a number sentence
	// while a higher-scored prose sentence survives. Non-fact sentences then fill
	// the residual budget by score.
	var selected []scoredSentence
	currentLen := 0
	seen := make(map[int]bool, len(ranked))
	for _, s := range ranked {
		if llm.ContainsQuantitativeFact(s.text) {
			selected = append(selected, s)
			currentLen += len(s.text)
			seen[s.index] = true
		}
	}
	for _, s := range ranked {
		if seen[s.index] {
			continue
		}
		if currentLen+len(s.text) > targetLen && len(selected) > 0 {
			break
		}
		selected = append(selected, s)
		currentLen += len(s.text)
	}
	sort.SliceStable(selected, func(i, j int) bool {
		return selected[i].index < selected[j].index
	})
	return selected
}

// splitSentences splits text into sentences at period/question/exclamation boundaries.
func splitSentences(text string) []string {
	var sentences []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '.' || text[i] == '!' || text[i] == '?' {
			// Check for sentence boundary (followed by space or end).
			if i+1 >= len(text) || text[i+1] == ' ' || text[i+1] == '\n' {
				sentence := strings.TrimSpace(text[start : i+1])
				if sentence != "" {
					sentences = append(sentences, sentence)
				}
				start = i + 1
			}
		}
	}
	// Remaining text.
	if start < len(text) {
		remaining := strings.TrimSpace(text[start:])
		if remaining != "" {
			sentences = append(sentences, remaining)
		}
	}
	return sentences
}

// containsNumber checks if a string contains any digit.
func containsNumber(s string) bool {
	for _, r := range s {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	return false
}
