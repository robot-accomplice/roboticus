// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 2. Complexity estimation regression tests (20+ cases)
// ---------------------------------------------------------------------------

func TestEstimateComplexity_Regression(t *testing.T) {
	tests := []struct {
		name     string
		req      *Request
		wantTier ModelTier
	}{
		// Simple signals -> TierSmall
		{name: "hello", req: &Request{Messages: []Message{{Role: "user", Content: "hello"}}}, wantTier: TierSmall},
		{name: "yes", req: &Request{Messages: []Message{{Role: "user", Content: "yes"}}}, wantTier: TierSmall},
		{name: "no", req: &Request{Messages: []Message{{Role: "user", Content: "no"}}}, wantTier: TierSmall},
		{name: "ok", req: &Request{Messages: []Message{{Role: "user", Content: "ok"}}}, wantTier: TierSmall},
		{name: "thanks", req: &Request{Messages: []Message{{Role: "user", Content: "thanks"}}}, wantTier: TierSmall},
		{name: "hi", req: &Request{Messages: []Message{{Role: "user", Content: "hi"}}}, wantTier: TierSmall},

		// Medium-length typical messages
		{name: "short question", req: &Request{Messages: []Message{
			{Role: "user", Content: "What is the capital of France?"},
		}}, wantTier: TierSmall},

		{name: "summarize a note", req: &Request{Messages: []Message{
			{Role: "user", Content: "Can you summarize the following paragraph for me? " + strings.Repeat("word ", 80)},
		}}, wantTier: TierSmall},

		// Complex content signals
		{name: "analyze architecture", req: &Request{Messages: []Message{
			{Role: "user", Content: "analyze the architecture trade-offs between microservices and monolith for our payment system"},
		}}, wantTier: TierSmall}, // short message, one complexity signal -> 0.05+0.1 = 0.15 -> TierSmall

		// Long message bumps tier
		{name: "long message 3500 chars", req: &Request{Messages: []Message{
			{Role: "user", Content: strings.Repeat("a", 3500)},
		}}, wantTier: TierMedium}, // 0.2 -> TierMedium

		{name: "15000 char message", req: &Request{Messages: []Message{
			{Role: "user", Content: strings.Repeat("a", 15000)},
		}}, wantTier: TierMedium}, // 0.3 -> TierMedium

		// Tools present
		{name: "few tools", req: &Request{
			Messages: []Message{{Role: "user", Content: "run the build"}},
			Tools:    makeToolDefs(3),
		}, wantTier: TierSmall}, // 0.15 -> TierSmall

		{name: "6 tools", req: &Request{
			Messages: []Message{{Role: "user", Content: "run the build"}},
			Tools:    makeToolDefs(6),
		}, wantTier: TierMedium}, // 0.15 + 0.10 = 0.25 -> TierMedium

		{name: "12 tools", req: &Request{
			Messages: []Message{{Role: "user", Content: "run the build"}},
			Tools:    makeToolDefs(12),
		}, wantTier: TierMedium}, // 0.15 + 0.10 = 0.25 -> TierMedium

		// Many conversation turns
		{name: "9 turns", req: &Request{
			Messages: makeMessages(9, "short message"),
		}, wantTier: TierSmall}, // 0.1 -> TierSmall (9 turns > 8)

		{name: "25 turns", req: &Request{
			Messages: makeMessages(25, "short message"),
		}, wantTier: TierMedium}, // 0.2 -> TierMedium (25 > 20)

		{name: "30 turns with tools", req: &Request{
			Messages: makeMessages(30, "short message"),
			Tools:    makeToolDefs(8),
		}, wantTier: TierLarge}, // 0.2 + 0.15 + 0.10 = 0.45 -> TierLarge

		// Long message + many turns + tools + complexity signal -> Frontier
		{name: "everything combined frontier", req: &Request{
			Messages: append(makeMessages(24, strings.Repeat("word ", 200)),
				Message{Role: "user", Content: "now analyze the performance implications of " + strings.Repeat("detail ", 1500)}),
			Tools: makeToolDefs(8),
		}, wantTier: TierFrontier}, // 0.3 + 0.2 + 0.15 + 0.10 + 0.05 = 0.80 -> TierFrontier

		// Mixed signals: simple words but many tools
		{name: "simple words many tools", req: &Request{
			Messages: []Message{{Role: "user", Content: "ok"}},
			Tools:    makeToolDefs(10),
		}, wantTier: TierSmall}, // -0.2 + 0.15 + 0.10 = 0.05 -> TierSmall

		// Long message + analyze -> TierMedium+
		{name: "long analyze request", req: &Request{Messages: []Message{
			{Role: "user", Content: "Please analyze the following code and explain why it fails: " + strings.Repeat("x", 5000)},
		}}, wantTier: TierMedium}, // 0.2 (3000+) + 0.05 (analyze) = 0.25 -> TierMedium

		// Empty request
		{name: "empty messages", req: &Request{Messages: []Message{}}, wantTier: TierSmall},

		// Multiple messages, last one is simple but total chars > 10000
		{name: "complex history simple last", req: &Request{
			Messages: append(makeMessages(5, strings.Repeat("detail ", 300)),
				Message{Role: "user", Content: "yes"}),
		}, wantTier: TierMedium}, // totalChars >10000 -> 0.3; "yes" simple signal doesn't fire because totalChars >100

		// Design keyword
		{name: "design keyword mid-length", req: &Request{Messages: []Message{
			{Role: "user", Content: "design a new API endpoint for user authentication with OAuth2 support " + strings.Repeat("detail ", 100)},
		}}, wantTier: TierSmall}, // 0.1 (>500 chars) + 0.05 (design) = 0.15 -> TierSmall
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := estimateComplexity(tc.req)
			tier := tierForComplexity(c)
			if tier != tc.wantTier {
				t.Errorf("complexity=%f tier=%d, want tier %d", float64(c), tier, tc.wantTier)
			}
		})
	}
}

// Verify the last case separately since the table entry comment was uncertain.
func TestEstimateComplexity_DesignKeywordMidLength(t *testing.T) {
	msg := "design a new API endpoint for user authentication with OAuth2 support " + strings.Repeat("detail ", 100)
	req := &Request{Messages: []Message{{Role: "user", Content: msg}}}
	c := estimateComplexity(req)
	// msg > 500 chars -> 0.1, "design" signal -> 0.05 = 0.15 -> TierSmall
	tier := tierForComplexity(c)
	if tier > TierMedium {
		t.Errorf("mid-length design request should be TierSmall or TierMedium, got %d", tier)
	}
}
