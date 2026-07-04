package mail

import "testing"

// appendDroppedSender records a distinct, bounded sample of allowlist-rejected senders so a
// dropped operator email surfaces at INFO (Rule 14). Distinct, capped, skips blanks.
func TestAppendDroppedSender(t *testing.T) {
	var s []string
	s = appendDroppedSender(s, "jon@concordlabs.ae")
	s = appendDroppedSender(s, "jon@concordlabs.ae") // dup ignored
	s = appendDroppedSender(s, "  ")                 // blank ignored
	s = appendDroppedSender(s, "someone@else.com")
	if len(s) != 2 {
		t.Fatalf("expected 2 distinct non-blank senders, got %d: %v", len(s), s)
	}
	// Bounded at 10.
	for i := 0; i < 20; i++ {
		s = appendDroppedSender(s, string(rune('a'+i))+"@x.com")
	}
	if len(s) > 10 {
		t.Fatalf("dropped-sender sample must be bounded at 10, got %d", len(s))
	}
}
