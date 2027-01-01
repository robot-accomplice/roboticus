// Code organization: part of package agent, split from context.go (~500-line cap).
package agent

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"roboticus/internal/llm"
)

// topicSummaryShare is the fraction of the whole budget that off-topic continuity
// summaries may occupy. They are continuity HINTS, not context bulk, so the share is
// deliberately small: crowding out active task evidence to carry summaries of
// unrelated topics inverts what the budget is for.
const topicSummaryShare = 0.08

func topicSummaryTokenBudget(remaining, totalBudget int) int {
	if remaining <= 0 || totalBudget <= 0 {
		return 0
	}
	return int(float64(totalBudget) * topicSummaryShare)
}

type topicSummaryCandidate struct {
	message llm.Message
	tokens  int
	score   int
	order   int
}

var currentSessionAnchorRe = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]+(?:-[A-Za-z0-9]+)+\b`)

type anchorCandidate struct {
	anchor  string
	context string
	named   bool
	score   int
	order   int
	tokens  int
}

func (cb *ContextBuilder) selectCurrentSessionTopicAnchors(messages []llm.Message, latestUserContent string, tokenBudget int) []llm.Message {
	if len(messages) == 0 || tokenBudget <= 0 || !wantsCurrentSessionTopicAnchor(latestUserContent) {
		return nil
	}
	latestUserContent = strings.TrimSpace(latestUserContent)
	if latestUserContent == "" {
		return nil
	}

	latestLower := strings.ToLower(latestUserContent)
	candidates := cb.collectTopicAnchorCandidates(messages, latestUserContent, latestLower, tokenBudget)
	if len(candidates) == 0 {
		return nil
	}

	if wantsReturnToPriorTopic(latestLower) {
		candidates = preferNamedAnchorCandidates(candidates)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score == candidates[j].score {
			return candidates[i].order > candidates[j].order
		}
		return candidates[i].score > candidates[j].score
	})

	return buildTopicAnchorMessages(candidates, tokenBudget)
}

func (cb *ContextBuilder) collectTopicAnchorCandidates(messages []llm.Message, latestUserContent, latestLower string, tokenBudget int) []anchorCandidate {
	latestTerms := relevanceTerms(latestUserContent)
	byAnchor := make(map[string]anchorCandidate)
	for i, msg := range messages {
		if (msg.Role != "user" && msg.Role != "assistant") || strings.TrimSpace(msg.Content) == "" || msg.Content == latestUserContent {
			continue
		}
		cb.scanMessageTopicAnchors(msg.Content, i, latestLower, latestTerms, tokenBudget, byAnchor)
	}
	candidates := make([]anchorCandidate, 0, len(byAnchor))
	for _, candidate := range byAnchor {
		candidates = append(candidates, candidate)
	}
	return candidates
}

func (cb *ContextBuilder) scanMessageTopicAnchors(content string, order int, latestLower string, latestTerms map[string]struct{}, tokenBudget int, byAnchor map[string]anchorCandidate) {
	for _, anchor := range currentSessionAnchorRe.FindAllString(content, -1) {
		normalized := strings.ToLower(strings.Trim(anchor, "`\"'.,;:()[]{}"))
		if len(normalized) < 8 || strings.Count(normalized, "-") == 0 {
			continue
		}
		context := topicSnippet(content)
		summary := fmt.Sprintf("[Current-session topic anchor] %s: %s", normalized, context)
		tokens := cb.estimateTokens(summary)
		if tokens <= 0 || tokens > tokenBudget {
			continue
		}
		score := relevanceScore(context, latestTerms) + 50 + order
		if strings.Contains(latestLower, normalized) {
			score += 200
		}
		named := isExplicitNamedConcernContext(strings.ToLower(context))
		if named {
			score += 300
		}
		if prev, ok := byAnchor[normalized]; !ok || score > prev.score {
			byAnchor[normalized] = anchorCandidate{
				anchor:  normalized,
				context: context,
				named:   named,
				score:   score,
				order:   order,
				tokens:  tokens,
			}
		}
	}
}

func preferNamedAnchorCandidates(candidates []anchorCandidate) []anchorCandidate {
	var namedCandidates []anchorCandidate
	for _, candidate := range candidates {
		if candidate.named {
			namedCandidates = append(namedCandidates, candidate)
		}
	}
	if len(namedCandidates) > 0 {
		return namedCandidates
	}
	return candidates
}

func buildTopicAnchorMessages(candidates []anchorCandidate, tokenBudget int) []llm.Message {
	used := 0
	var selected []llm.Message
	for _, candidate := range candidates {
		if used+candidate.tokens > tokenBudget {
			continue
		}
		label := "Current-session topic anchor"
		content := fmt.Sprintf("[%s] %s: %s", label, candidate.anchor, candidate.context)
		if candidate.named {
			label = "Current-session named narrowed topic"
			content = fmt.Sprintf("[%s] %s: This is the named answer to what the discussion narrowed to. Prefer this named concern when the user asks to return to the original or narrowed topic; treat earlier broad brainstorm summaries as background, not the narrowed answer. Evidence: %s", label, candidate.anchor, candidate.context)
		}
		selected = append(selected, llm.Message{
			Role:        "system",
			Content:     content,
			ContextKind: llm.ContextKindTopicSummary,
		})
		used += candidate.tokens
		if len(selected) >= 3 {
			break
		}
	}
	return selected
}

func isExplicitNamedConcernContext(contextLower string) bool {
	return strings.Contains(contextLower, "narrowed concern") ||
		strings.Contains(contextLower, "call that") ||
		strings.Contains(contextLower, "call this") ||
		strings.Contains(contextLower, "named concern") ||
		strings.Contains(contextLower, "name for")
}

func wantsReturnToPriorTopic(textLower string) bool {
	return strings.Contains(textLower, "return to") ||
		strings.Contains(textLower, "back to") ||
		strings.Contains(textLower, "original topic") ||
		strings.Contains(textLower, "narrow")
}

func wantsCurrentSessionTopicAnchor(text string) bool {
	terms := relevanceTerms(text)
	for _, term := range []string{
		"original", "topic", "narrow", "narrowed", "concern", "hypothesis",
		"return", "resume", "interruption", "continuity", "preserve", "replaced",
	} {
		if _, ok := terms[term]; ok {
			return true
		}
	}
	return false
}

func (cb *ContextBuilder) selectTopicSummaries(blocks []TopicBlock, latestUserContent string, tokenBudget int) []llm.Message {
	if len(blocks) == 0 || tokenBudget <= 0 {
		return nil
	}

	latestTerms := relevanceTerms(latestUserContent)
	candidates := make([]topicSummaryCandidate, 0, len(blocks))
	for i, block := range blocks {
		summary := SummarizeTopicBlock(block)
		tokens := cb.estimateTokens(summary)
		if tokens <= 0 {
			continue
		}
		score := relevanceScore(summary, latestTerms)
		// Recency is a tiebreaker, not the primary selection criterion.
		score += i
		candidates = append(candidates, topicSummaryCandidate{
			message: llm.Message{
				Role:        "system",
				Content:     summary,
				ContextKind: llm.ContextKindTopicSummary,
			},
			tokens: tokens,
			score:  score,
			order:  i,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score == candidates[j].score {
			return candidates[i].order > candidates[j].order
		}
		return candidates[i].score > candidates[j].score
	})

	var selected []topicSummaryCandidate
	used := 0
	for _, candidate := range candidates {
		if used+candidate.tokens > tokenBudget {
			continue
		}
		selected = append(selected, candidate)
		used += candidate.tokens
	}
	sort.SliceStable(selected, func(i, j int) bool {
		return selected[i].order < selected[j].order
	})

	messages := make([]llm.Message, 0, len(selected))
	for _, candidate := range selected {
		messages = append(messages, candidate.message)
	}
	return messages
}

func relevanceTerms(text string) map[string]struct{} {
	terms := make(map[string]struct{})
	for _, raw := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(raw) < 4 || isTopicStopword(raw) {
			continue
		}
		terms[raw] = struct{}{}
	}
	if _, ok := terms["interrupted"]; ok {
		addImpliedContinuityTerms(terms)
	}
	if _, ok := terms["interruption"]; ok {
		addImpliedContinuityTerms(terms)
	}
	if _, ok := terms["continuity"]; ok {
		addImpliedContinuityTerms(terms)
	}
	return terms
}

func addImpliedContinuityTerms(terms map[string]struct{}) {
	for _, term := range []string{"context", "pressure", "reflection", "window", "resume", "preserve"} {
		terms[term] = struct{}{}
	}
}

func relevanceScore(text string, terms map[string]struct{}) int {
	if len(terms) == 0 {
		return 0
	}
	score := 0
	for term := range terms {
		if strings.Contains(strings.ToLower(text), term) {
			score += 100
		}
	}
	return score
}

func isTopicStopword(term string) bool {
	switch term {
	case "about", "again", "also", "because", "could", "from", "have", "into", "just", "please", "return", "should", "that", "there", "this", "what", "when", "where", "with", "would":
		return true
	default:
		return false
	}
}
