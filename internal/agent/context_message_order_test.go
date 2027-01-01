package agent

import "testing"

import "roboticus/internal/llm"

// The grounding block is built once per turn and carries "## Selected Tools", so it sits in front
// of the turn's user message on EVERY call: the model reads the tools before the task, and a fixed
// position keeps each call of a ReAct turn a KV-cache prefix of the next. The old rule appended it
// last once tool results existed; that moved it between call 1 and call 2 and made every call
// re-read its tail (21-call EA turn, 2026-11-25).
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
			// Mid-ReAct: tool results follow the question. Grounding stays where call 1 put it,
			// in front of the question, so the tool history extends the cached prefix.
			name: "react continuation keeps grounding in front of the question",
			messages: []llm.Message{
				{Role: "system", Content: "PREAMBLE"},
				{Role: "user", Content: "Q1"},
				{Role: "assistant", Content: "CALL"},
				{Role: "tool", Content: "RESULT"},
			},
			want: []string{"PREAMBLE", "GROUNDING", "Q1", "CALL", "RESULT"},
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
