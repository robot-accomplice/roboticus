package agent

import (
	"strings"
	"testing"
)

// TestSanitizeModelOutput_LargeBenignNotEmptied pins the fail-loud fix
// (injection-output-cap-fail-loud): a legitimately large, clean model output
// must not be silently emptied by the L4 scan. Before the fix, ScanOutput
// returned 1.0 (IsBlocked) for any output over the cap, so SanitizeModelOutput
// returned "" — the entire response vanished with no log, event, or reason.
func TestSanitizeModelOutput_LargeBenignNotEmptied(t *testing.T) {
	d := NewInjectionDetector()
	big := strings.Repeat("The report looks good. ", maxOutputScanBytes/10)
	if len(big) <= maxOutputScanBytes {
		t.Fatalf("test setup: blob must exceed the output cap (%d bytes)", len(big))
	}
	if out := SanitizeModelOutput(big, []byte("secret"), d); out == "" {
		t.Fatal("a large benign model output must not be silently emptied by the L4 scan")
	}
}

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
