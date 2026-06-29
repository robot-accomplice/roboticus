package llm

import "testing"

func TestStripDefaultModelTag(t *testing.T) {
	cases := map[string]string{
		"ollama/phi4-mini:latest":       "ollama/phi4-mini",
		"phi4-mini:latest":              "phi4-mini",
		"ollama/phi4-mini":              "ollama/phi4-mini",
		"openrouter/openai/gpt-4o-mini": "openrouter/openai/gpt-4o-mini",
	}
	for input, want := range cases {
		if got := StripDefaultModelTag(input); got != want {
			t.Fatalf("StripDefaultModelTag(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestComparisonModelKey_CollapsesLatestTag(t *testing.T) {
	a := ComparisonModelKey("ollama/phi4-mini:latest")
	b := ComparisonModelKey("ollama/phi4-mini")
	if a != b {
		t.Fatalf("comparison keys differ: %q vs %q", a, b)
	}
}

func TestModelSpecsMatch_AcceptsProviderAndBareAliases(t *testing.T) {
	pairs := [][2]string{
		{"ollama/phi4-mini:latest", "ollama/phi4-mini"},
		{"ollama/phi4-mini:latest", "phi4-mini:latest"},
		{"ollama/phi4-mini", "phi4-mini"},
	}
	for _, pair := range pairs {
		if !ModelSpecsMatch(pair[0], pair[1]) {
			t.Fatalf("ModelSpecsMatch(%q, %q) = false, want true", pair[0], pair[1])
		}
	}
	if ModelSpecsMatch("ollama/phi4-mini", "ollama/gemma4") {
		t.Fatal("unrelated models must not match")
	}
}
