package agent

import "testing"

import "kopos/internal/llm"

// The grounding block's bytes change on every inference, so its position decides how much of
// the prompt llama.cpp has to re-prefill. These tests pin the two cases apart, because the
// measured defect was that ONE rule served both: inside a ReAct turn the "latest user message"
// is the original question at the FRONT, so inserting in front of it put a per-inference block
// ahead of every tool result. Measured on loyd (run 263c5da5, the 703s row): cache_n stuck at
// 5287 for nine attempts while prompt_n reached 8990, 43,838 tokens re-prefilled in one turn.
func TestPlaceDynamicGrounding(t *testing.T) {
	grounding := llm.Message{Role: "system", Content: "GROUNDING"}

	cases := []struct {
		name     string
		messages []llm.Message
		// want is the content at each position after placement.
		want []string
	}{
		{
			// A new user turn: the instruction must be the last thing the model reads, so
			// grounding goes in FRONT of it. The bundled 3B answered the recorded request
			// 16/16 with grounding in front and 1/16 with it after (RCA
			// continuity_topic_anchor_ready).
			name: "new user turn puts grounding in front of the instruction",
			messages: []llm.Message{
				{Role: "system", Content: "PREAMBLE"},
				{Role: "user", Content: "Q1"},
				{Role: "assistant", Content: "A1"},
				{Role: "user", Content: "Q2"},
			},
			want: []string{"PREAMBLE", "Q1", "A1", "GROUNDING", "Q2"},
		},
		{
			// Mid-ReAct: tool results follow the question. Grounding goes LAST, so the tool
			// history stays inside the cached prefix.
			name: "react continuation puts grounding after the tool results",
			messages: []llm.Message{
				{Role: "system", Content: "PREAMBLE"},
				{Role: "user", Content: "Q1"},
				{Role: "assistant", Content: "CALL"},
				{Role: "tool", Content: "RESULT"},
			},
			want: []string{"PREAMBLE", "Q1", "CALL", "RESULT", "GROUNDING"},
		},
		{
			// The trailing overlay is a system message deliberately kept after the user turn.
			// It is not an exchange, so it must not flip the placement rule.
			name: "trailing system overlay does not count as a continuation",
			messages: []llm.Message{
				{Role: "system", Content: "PREAMBLE"},
				{Role: "user", Content: "Q1"},
				{Role: "system", Content: "OVERLAY"},
			},
			want: []string{"PREAMBLE", "GROUNDING", "Q1", "OVERLAY"},
		},
		{
			name: "agent-initiated turn with no user message appends",
			messages: []llm.Message{
				{Role: "system", Content: "PREAMBLE"},
			},
			want: []string{"PREAMBLE", "GROUNDING"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := placeDynamicGrounding(append([]llm.Message(nil), tc.messages...), grounding)
			if len(got) != len(tc.want) {
				t.Fatalf("length = %d, want %d", len(got), len(tc.want))
			}
			for i := range tc.want {
				if got[i].Content != tc.want[i] {
					t.Errorf("position %d = %q, want %q", i, got[i].Content, tc.want[i])
				}
			}
		})
	}
}
