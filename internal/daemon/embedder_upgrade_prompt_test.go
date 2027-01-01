package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestShouldPromptEmbedderUpgrade encodes WHY the notice fires: never for operators
// already on (or defaulted to) the built-in engine, exactly once per version for
// those still on the external engine, and again after a version bump ("ask later"
// returns on the next upgrade, not on every restart).
func TestShouldPromptEmbedderUpgrade(t *testing.T) {
	cases := []struct {
		name        string
		engine      llm.EngineKind
		shownForVer string
		currentVer  string
		wantPrompt  bool
	}{
		{"bundled never prompts", llm.EngineBundled, "", "1.2.0", false},
		{"bundled never prompts even after upgrade", llm.EngineBundled, "1.1.0", "1.2.0", false},
		{"legacy, never shown -> prompt", llm.EngineProvider, "", "1.2.0", true},
		{"legacy, already shown this version -> silent", llm.EngineProvider, "1.2.0", "1.2.0", false},
		{"legacy, shown for older version -> re-prompt on upgrade", llm.EngineProvider, "1.1.0", "1.2.0", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldPromptEmbedderUpgrade(tc.engine, tc.shownForVer, tc.currentVer); got != tc.wantPrompt {
				t.Fatalf("shouldPromptEmbedderUpgrade = %v, want %v", got, tc.wantPrompt)
			}
		})
	}
}

// TestEmbedderUpgradeOperatorText pins the layman-language contract: the explanation
// must not leak the internal jargon the spec forbids, and must give the operator the
// concrete switch command plus the do-nothing option.
func TestEmbedderUpgradeOperatorText(t *testing.T) {
	text := embedderUpgradeOperatorText()
	// The jargon check is on the explanatory PROSE, not the verbatim command the user must
	// type: the canonical config value is bundled-llama.cpp and there is no jargon-free
	// substitute for a literal value the operator copies into `config set`. Retiring the bare
	// "bundled" (rule bundled-llama-cpp-is-the-only-bundled-runtime-name) is why the value,
	// and thus the token "llama", is unavoidable here.
	lower := strings.ToLower(text)
	prose := strings.ReplaceAll(lower, "bundled-llama.cpp", "")
	for _, jargon := range []string{"sidecar", "vector", "gguf", "llama", "nomic"} {
		if strings.Contains(prose, jargon) {
			t.Errorf("operator prose leaks jargon %q: %q", jargon, text)
		}
	}
	if !strings.Contains(text, "roboticus config set memory.embedding_engine bundled-llama.cpp") {
		t.Error("operator copy must include the exact switch command")
	}
	if !strings.Contains(lower, "do nothing") {
		t.Error("operator copy must offer the keep-current (do nothing) option")
	}
}
