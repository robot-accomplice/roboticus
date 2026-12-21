package llm

import "testing"

func TestIsProviderReplayTranscript_DetectsMixedAndResultEchoes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{
			name: "pure replay transcript",
			in:   "Assistant content: checking\nAssistant requested tool get_config with arguments {}.",
			want: true,
		},
		{
			name: "prose followed by tool call replay (turn 08c9e695)",
			in:   "I need to store these details for future reference. Let me record the key facts. Assistant requested tool recall_memory with arguments {\"topic\":\"quiz\"}.",
			want: true,
		},
		{
			name: "tool result replay echo (turn e1b67ad3)",
			in:   "Tool result from get_config: {\"telegram\": {}}",
			want: true,
		},
		{
			name: "ordinary user-facing reply",
			in:   "I switched your daily book review reminder to deliver here on Telegram.",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsProviderReplayTranscript(tc.in); got != tc.want {
				t.Fatalf("IsProviderReplayTranscript(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
