package daemon

import (
	"bytes"
	"testing"

	"roboticus/internal/session"
)

// Per-SESSION trust-boundary rotation must satisfy two opposing properties at once:
// STABLE within a session (so the signed system-prompt prefix's KV-cache is preserved and
// the same key that signs a turn's prompt verifies that turn's output), yet DISTINCT across
// sessions (so a [BOUNDARY] sig leaked in one session cannot be replayed in another — the
// reuse window shrinks from the whole process lifetime to a single session).
func TestSessionBoundaryKey_PerSessionRotation(t *testing.T) {
	s1 := session.New("s1", "agent-1", "Bot")

	k1, err := sessionBoundaryKey(s1)
	if err != nil {
		t.Fatalf("first key generation failed: %v", err)
	}
	if len(k1) == 0 {
		t.Fatal("expected a non-empty generated boundary key")
	}

	// Stable within the session: a later turn reuses the same key (KV-cache preserved,
	// sign/verify symmetric).
	k1again, err := sessionBoundaryKey(s1)
	if err != nil {
		t.Fatalf("second lookup failed: %v", err)
	}
	if !bytes.Equal(k1, k1again) {
		t.Fatal("boundary key must stay stable within a session")
	}

	// Distinct across sessions: a fresh session gets its own key.
	s2 := session.New("s2", "agent-1", "Bot")
	k2, err := sessionBoundaryKey(s2)
	if err != nil {
		t.Fatalf("second-session key generation failed: %v", err)
	}
	if bytes.Equal(k1, k2) {
		t.Fatal("distinct sessions must receive distinct boundary keys")
	}
}
