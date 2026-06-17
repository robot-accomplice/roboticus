package pipeline

import (
	"context"
	"fmt"
	"strings"
)

// ── Topic Tag Derivation ────────────────────────────────────────────────────
// Matches Rust's text_overlap_score + topic tag assignment.
// Messages with >0.3 text overlap continue the same topic; otherwise, a new
// topic is assigned (incrementing tag: "topic-1", "topic-2", etc.).

// deriveTopicTag computes the topic tag for a new message by comparing it
// against recent session messages using text overlap scoring.
func (p *Pipeline) deriveTopicTag(session *Session, content string) string {
	msgs := session.Messages()
	if len(msgs) == 0 {
		return "topic-1"
	}

	// Find the current topic tag from the most recent persisted message. A
	// continuation must inherit that tag; defaulting continuations to topic-1
	// splits user/assistant pairs and destroys topic summaries.
	currentTag := "topic-1"
	for i := len(msgs) - 1; i >= 0; i-- {
		if tag := strings.TrimSpace(msgs[i].TopicTag); tag != "" {
			currentTag = tag
			break
		}
	}

	// Compare with the most recent assistant/user message content.
	lastContent := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" || msgs[i].Role == "user" {
			lastContent = msgs[i].Content
			break
		}
	}
	if lastContent == "" {
		return currentTag
	}

	// Text overlap scoring (Rust: text_overlap_score).
	overlap := textOverlapScore(content, lastContent)
	if overlap > 0.3 {
		return currentTag // Continuation of same topic.
	}

	// New topic: scan DB for highest topic number and increment.
	if p.store != nil {
		var maxTag string
		row := p.store.QueryRowContext(context.Background(),
			`SELECT topic_tag FROM session_messages WHERE session_id = ? AND topic_tag IS NOT NULL
			 ORDER BY created_at DESC LIMIT 1`,
			session.ID,
		)
		if err := row.Scan(&maxTag); err == nil && strings.HasPrefix(maxTag, "topic-") {
			currentTag = maxTag
		}
	}

	// Parse topic number and increment.
	num := 1
	if _, err := parseTopicNum(currentTag); err == nil {
		num, _ = parseTopicNum(currentTag)
		num++
	}
	return topicTagFromNum(num)
}

// textOverlapScore computes the Jaccard similarity between two texts using
// word-level tokens. Returns 0.0–1.0. Matches Rust's text_overlap_score.
func textOverlapScore(a, b string) float64 {
	wordsA := tokenizeWords(a)
	wordsB := tokenizeWords(b)
	if len(wordsA) == 0 || len(wordsB) == 0 {
		return 0.0
	}

	setA := make(map[string]bool, len(wordsA))
	for _, w := range wordsA {
		setA[w] = true
	}

	intersection := 0
	setB := make(map[string]bool, len(wordsB))
	for _, w := range wordsB {
		setB[w] = true
		if setA[w] {
			intersection++
		}
	}

	union := len(setA)
	for w := range setB {
		if !setA[w] {
			union++
		}
	}
	if union == 0 {
		return 0.0
	}
	return float64(intersection) / float64(union)
}

func tokenizeWords(text string) []string {
	text = strings.ToLower(text)
	words := strings.FieldsFunc(text, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	// Filter short words.
	var result []string
	for _, w := range words {
		if len(w) >= 3 {
			result = append(result, w)
		}
	}
	return result
}

func parseTopicNum(tag string) (int, error) {
	var n int
	_, err := parseTopicNumHelper(tag, &n)
	return n, err
}

func parseTopicNumHelper(tag string, n *int) (bool, error) {
	if !strings.HasPrefix(tag, "topic-") {
		return false, nil
	}
	num := 0
	for _, c := range tag[6:] {
		if c >= '0' && c <= '9' {
			num = num*10 + int(c-'0')
		} else {
			break
		}
	}
	*n = num
	return true, nil
}

func topicTagFromNum(n int) string {
	return fmt.Sprintf("topic-%d", n)
}
