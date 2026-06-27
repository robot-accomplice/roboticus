package channel

import (
	"strconv"
	"testing"
)

// TestMarkDeniedSenderSeen pins the throttle behind the visible channel-deny signal
// (triage #8): the first deny from a sender is reported (WARN), repeats are not (DEBUG),
// distinct senders each report once, and the seen-set stays bounded under a flood of
// distinct IDs (reset at the cap) rather than growing without limit.
func TestMarkDeniedSenderSeen(t *testing.T) {
	deniedSenderMu.Lock()
	deniedSenderSeen = make(map[string]struct{})
	deniedSenderMu.Unlock()

	if !markDeniedSenderSeen("telegram:1") {
		t.Fatal("first deny from a sender must report (WARN)")
	}
	if markDeniedSenderSeen("telegram:1") {
		t.Fatal("a repeat deny from the same sender must NOT report (DEBUG)")
	}
	if !markDeniedSenderSeen("telegram:2") {
		t.Fatal("a distinct sender must report on its first deny")
	}

	// Flood with distinct IDs past the cap: the set resets rather than growing
	// unbounded, so it never exceeds the cap.
	for i := 0; i < deniedSenderSeenCap+50; i++ {
		markDeniedSenderSeen("flood:" + strconv.Itoa(i))
	}
	deniedSenderMu.Lock()
	n := len(deniedSenderSeen)
	deniedSenderMu.Unlock()
	if n > deniedSenderSeenCap {
		t.Fatalf("seen-set grew unbounded: %d entries, cap %d", n, deniedSenderSeenCap)
	}
}
