package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// responseSpaceShaping controls generation length by an in-prompt directive instead of a hard
// max_tokens cap: it fires ONLY when response headroom is genuinely tight (so an ample budget
// never invites verbosity), and stays silent when the window is unknown.
func TestResponseSpaceShaping(t *testing.T) {
	msgs := []llm.Message{{Content: strings.Repeat("x", 4000)}} // ~1000 input tokens

	// Ample headroom (large window): no hint — advertising a big budget would invite verbosity.
	ample := NewContextBuilder(ContextConfig{ModelContextWindow: 16384, CharsPerToken: 4})
	if _, ok := ample.responseSpaceShaping(msgs); ok {
		t.Fatalf("ample headroom must emit no shaping hint")
	}

	// Tight headroom (small window near the input): hint fires and names the remaining space.
	tight := NewContextBuilder(ContextConfig{ModelContextWindow: 1500, CharsPerToken: 4})
	msg, ok := tight.responseSpaceShaping(msgs)
	if !ok {
		t.Fatalf("tight headroom must emit a shaping hint")
	}
	if msg.Role != "system" || !strings.Contains(msg.Content, "Response space is limited") {
		t.Fatalf("unexpected shaping message: role=%q content=%q", msg.Role, msg.Content)
	}

	// Unknown window: no reliable budget, so no hint.
	unknown := NewContextBuilder(ContextConfig{ModelContextWindow: 0, CharsPerToken: 4})
	if _, ok := unknown.responseSpaceShaping(msgs); ok {
		t.Fatalf("unknown window must emit no shaping hint")
	}
}
