package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// buildBudgetPressuredWindow returns a long history that exceeds a tight budget,
// forcing CompactContext past stage 1 so the seam's behavior is observable.
func buildBudgetPressuredWindow() []llm.Message {
	msgs := []llm.Message{{Role: "system", Content: "You are a helpful assistant."}}
	for i := 0; i < 12; i++ {
		msgs = append(msgs,
			llm.Message{Role: "user", Content: strings.Repeat("old user filler content ", 20)},
			llm.Message{Role: "assistant", Content: strings.Repeat("old assistant filler content ", 20)},
		)
	}
	// Recent tail (these are what the digest runner leaves verbatim).
	msgs = append(msgs,
		llm.Message{Role: "user", Content: "What is the current status?"},
		llm.Message{Role: "assistant", Content: "The build is green."},
	)
	return msgs
}

// TestCompactContextWithDigest_GateOff_IsInert proves the seam is byte-for-byte
// identical to the existing ladder when the flag is OFF (the default), EVEN when
// a digest is present. This is the zero-live-change-by-default guarantee: with the
// gate off there must be NO change to context-assembly behavior.
func TestCompactContextWithDigest_GateOff_IsInert(t *testing.T) {
	msgs := buildBudgetPressuredWindow()
	budget := estimateTokens(msgs) / 2 // force budget pressure

	// A digest exists, but the gate is OFF, so it must be ignored entirely.
	digest := []llm.Message{{Role: "system", Content: "[digest] DIGEST-MARKER-12345 preserved fact"}}

	want := CompactContext(msgs, budget)
	got := CompactContextWithDigest(msgs, budget, false, digest)

	if !equalMessages(got, want) {
		t.Fatalf("gate OFF must equal the ladder byte-for-byte.\n got: %v\nwant: %v", got, want)
	}
	// And the digest content must never appear when the gate is off.
	for _, m := range got {
		if strings.Contains(m.Content, "DIGEST-MARKER-12345") {
			t.Fatalf("gate OFF leaked digest content into the assembled context: %q", m.Content)
		}
	}
}

// TestCompactContextWithDigest_GateOn_PrefersDigest proves that when the flag is
// ON and a fresh digest exists, the seam consumes the digest (the digest content
// appears in the result), instead of running the ladder over the raw older
// history.
func TestCompactContextWithDigest_GateOn_PrefersDigest(t *testing.T) {
	msgs := buildBudgetPressuredWindow()
	budget := estimateTokens(msgs) / 2

	digest := []llm.Message{{Role: "system", Content: "[digest] DIGEST-MARKER-12345 preserved fact"}}

	got := CompactContextWithDigest(msgs, budget, true, digest)

	found := false
	for _, m := range got {
		if strings.Contains(m.Content, "DIGEST-MARKER-12345") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("gate ON with a fresh digest must prefer the digest; marker absent in result: %v", got)
	}
	// The verbatim recent tail must survive too.
	foundTail := false
	for _, m := range got {
		if strings.Contains(m.Content, "current status") {
			foundTail = true
			break
		}
	}
	if !foundTail {
		t.Fatalf("gate ON dropped the verbatim recent tail; result: %v", got)
	}
}

// TestCompactContextWithDigest_GateOn_NoDigest_FallsBackToLadder proves the
// ladder remains the fallback even when the flag is on: with no digest available,
// the result equals CompactContext exactly.
func TestCompactContextWithDigest_GateOn_NoDigest_FallsBackToLadder(t *testing.T) {
	msgs := buildBudgetPressuredWindow()
	budget := estimateTokens(msgs) / 2

	want := CompactContext(msgs, budget)
	got := CompactContextWithDigest(msgs, budget, true, nil)

	if !equalMessages(got, want) {
		t.Fatalf("gate ON with no digest must fall back to the ladder.\n got: %v\nwant: %v", got, want)
	}
}

func equalMessages(a, b []llm.Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Role != b[i].Role || a[i].Content != b[i].Content {
			return false
		}
	}
	return true
}
