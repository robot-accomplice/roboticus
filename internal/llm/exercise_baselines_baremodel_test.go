package llm

import "testing"

// TestBareModelName locks the H3 fix: strip the provider prefix at the LAST '/'
// so every baseline lookup agrees on a provider/org/model spec (the bug was
// LookupBaselineQuality using the FIRST '/').
func TestBareModelName(t *testing.T) {
	cases := map[string]string{
		"gemma3:13b":                  "gemma3:13b", // no provider
		"ollama/gemma3:13b":           "gemma3:13b", // single prefix
		"openrouter/anthropic/claude": "claude",     // multi-segment -> model only
		"deepseek/deepseek-v4-pro":    "deepseek-v4-pro",
	}
	for in, want := range cases {
		if got := bareModelName(in); got != want {
			t.Errorf("bareModelName(%q) = %q, want %q", in, got, want)
		}
	}
}
