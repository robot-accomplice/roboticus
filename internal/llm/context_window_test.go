package llm

import "testing"

func TestContextWindowForModel(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		// Known families resolve to their real input window (provider prefix stripped).
		{"openai/gpt-4o-mini", 128000},
		{"gpt-4o", 128000},
		{"gpt-4-turbo", 128000},
		{"anthropic/claude-3-5-sonnet", 200000},
		{"deepseek/deepseek-v4-flash", 65536},
		{"ollama/llama3.1:8b", 131072},
		{"ollama/qwen3:30b-a3b", 32768},
		{"phi4-mini:latest", 16384},
		{"gemma3:4b-it-qat", 8192},
		// Case-insensitive.
		{"OpenAI/GPT-4o", 128000},
		// Unknown models return 0 so the caller falls back to the configured tier
		// (never over-estimate a window we don't know).
		{"some-unknown-model-xyz", 0},
		{"", 0},
	}
	for _, c := range cases {
		if got := ContextWindowForModel(c.model); got != c.want {
			t.Errorf("ContextWindowForModel(%q) = %d, want %d", c.model, got, c.want)
		}
	}
}
