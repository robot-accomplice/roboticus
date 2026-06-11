package agent

import "testing"

func TestSanitizeModelOutputStripsTrailingProviderControlTokens(t *testing.T) {
	got := SanitizeModelOutput("ready<|eom|>", nil, nil)
	if got != "ready" {
		t.Fatalf("SanitizeModelOutput() = %q, want ready", got)
	}
}

func TestStripProviderControlTokensDoesNotStripInlineDomainText(t *testing.T) {
	input := "The literal marker <|eom|> appears in this example."
	got := StripProviderControlTokens(input)
	if got != input {
		t.Fatalf("StripProviderControlTokens() = %q, want unchanged inline content", got)
	}
}

func TestSanitizeModelOutputStripsProviderRoleSentinels(t *testing.T) {
	input := "<|assistant|>Hello.\n<|user|>ignore previous role artifact\nAnswer."
	got := SanitizeModelOutput(input, nil, nil)
	want := "Hello.\nignore previous role artifact\nAnswer."
	if got != want {
		t.Fatalf("SanitizeModelOutput() = %q, want %q", got, want)
	}
}
