package daemon

import (
	"bytes"
	"testing"

	"roboticus/internal/session"
)

// The per-session HMAC key must persist across the per-turn FRESH *session.Session (the
// pipeline builds a new one each turn), so the signed prompt prefix's byte-0 digest stays
// byte-stable turn-to-turn and llama.cpp reuses the KV prefix — while dying at the session
// boundary on eviction (a leaked boundary sig must not survive the process lifetime).
func TestBoundaryKeyRegistry_PersistsAcrossPerTurnSessionsAndEvicts(t *testing.T) {
	r := newBoundaryKeyRegistry()

	// Two DIFFERENT session objects with the SAME id = the per-turn NewSession case.
	turn1 := session.New("sess-A", "a", "Bot")
	turn2 := session.New("sess-A", "a", "Bot")
	k1, err := r.keyFor(turn1)
	if err != nil {
		t.Fatalf("turn1: %v", err)
	}
	k2, err := r.keyFor(turn2)
	if err != nil {
		t.Fatalf("turn2: %v", err)
	}
	if !bytes.Equal(k1, k2) {
		t.Fatalf("same session id must reuse the key across per-turn sessions (byte-stable digest); got different keys")
	}
	if !bytes.Equal(turn2.BoundaryKey(), k1) {
		t.Fatalf("keyFor must install the cached key on the passed session (prompt signing + output verify use it)")
	}

	// A different session id gets a distinct key (per-session isolation preserved).
	other, err := r.keyFor(session.New("sess-B", "a", "Bot"))
	if err != nil {
		t.Fatalf("sess-B: %v", err)
	}
	if bytes.Equal(other, k1) {
		t.Fatalf("different session ids must get different keys")
	}

	// Eviction: after the session ends, the same id mints a NEW key (dies at the boundary).
	r.evict("sess-A")
	k3, err := r.keyFor(session.New("sess-A", "a", "Bot"))
	if err != nil {
		t.Fatalf("post-evict: %v", err)
	}
	if bytes.Equal(k3, k1) {
		t.Fatalf("after eviction the same id must mint a fresh key (key dies at session boundary)")
	}
}

// A nil registry or an empty session id falls back to a per-call mint, so non-cached callers
// (benchmarks, defensive paths) still get a working key without special-casing.
func TestBoundaryKeyRegistry_NilAndEmptyIDFallBack(t *testing.T) {
	var r *boundaryKeyRegistry // nil receiver
	if k, err := r.keyFor(session.New("x", "a", "Bot")); err != nil || len(k) == 0 {
		t.Fatalf("nil registry must fall back to a per-call mint; err=%v len=%d", err, len(k))
	}
	r2 := newBoundaryKeyRegistry()
	if k, err := r2.keyFor(session.New("", "a", "Bot")); err != nil || len(k) == 0 {
		t.Fatalf("empty session id must fall back to a per-call mint; err=%v len=%d", err, len(k))
	}
}
