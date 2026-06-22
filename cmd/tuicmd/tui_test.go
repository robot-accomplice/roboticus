package tuicmd

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestPresentRunnerError_UnconfiguredModelIsCleanNotBarf pins the operator-
// reported leak: an unconfigured-model fallback must NOT barf a raw error onto
// the TUI. The presented message must be the actionable recovery copy, carry
// the "framework" role (so the TUI renders it as a message, not via the raw
// ERROR-log path), and contain none of the raw provider/transport markers.
func TestPresentRunnerError_UnconfiguredModelIsCleanNotBarf(t *testing.T) {
	err := core.NewError(core.ErrLLM, "no providers available")
	resp := presentRunnerError(err)

	if resp.Role != "framework" {
		t.Errorf("role = %q, want %q", resp.Role, "framework")
	}
	if strings.TrimSpace(resp.Content) == "" {
		t.Fatal("content must not be empty")
	}
	if !strings.Contains(resp.Content, "usable model configured") {
		t.Errorf("content should point at the recovery path, got %q", resp.Content)
	}
	// The raw error string must never leak through verbatim.
	if strings.Contains(resp.Content, "no providers available") {
		t.Errorf("raw error leaked into user-facing content: %q", resp.Content)
	}
}

// TestPresentRunnerError_RawTransportErrorIsSanitized ensures an arbitrary raw
// transport/error dump (the kind that previously hit addLog("ERROR: "+...)) is
// never surfaced verbatim — it collapses to the generic clean message.
func TestPresentRunnerError_RawTransportErrorIsSanitized(t *testing.T) {
	raw := `{"error":{"message":"connection reset by peer","type":"transport"}}`
	resp := presentRunnerError(core.NewError(core.ErrLLM, raw))

	if resp.Role != "framework" {
		t.Errorf("role = %q, want %q", resp.Role, "framework")
	}
	if strings.Contains(resp.Content, "connection reset by peer") || strings.Contains(resp.Content, `{"error"`) {
		t.Errorf("raw transport detail leaked into user-facing content: %q", resp.Content)
	}
	if strings.TrimSpace(resp.Content) == "" {
		t.Fatal("content must not be empty")
	}
}
