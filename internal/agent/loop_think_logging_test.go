package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// systemHeadDigest is the ONLY log field that answers "did the cacheable prefix move?".
// It must fingerprint the FIRST system message (msg[0], the stable HMAC-wrapped prompt) and
// must be blind to the LAST system message (the dynamic grounding tail, whose trust-boundary
// marker rotates every turn by design).
//
// Reading it from the wrong end is not a hypothetical. Two sessions (2026-07-17 and
// 2026-11-23) read the rotating tail, concluded the per-session trust-boundary key rotated
// mid-session, and spent their investigation on a defect that does not exist. If someone
// "fixes" this helper to walk backward, the digest starts rotating every turn, the only real
// cache-stability signal dies, and the next investigation repeats the same false diagnosis
// with the log appearing to confirm it.
func TestSystemHeadDigest_FingerprintsTheHeadAndIgnoresTheRotatingTail(t *testing.T) {
	head := llm.Message{Role: "system", Content: "<<<TRUST_BOUNDARY:stablekey>>>FIRMWARE"}
	user := llm.Message{Role: "user", Content: "hello"}

	turn1 := []llm.Message{head, user, {Role: "system", Content: "<<<TRUST_BOUNDARY:rotates-a>>>Local time 09:00"}}
	turn2 := []llm.Message{head, user, {Role: "system", Content: "<<<TRUST_BOUNDARY:rotates-b>>>Local time 09:01"}}

	d1, d2 := systemHeadDigest(turn1), systemHeadDigest(turn2)
	if d1 != d2 {
		t.Fatalf("digest moved when only the dynamic tail changed: %q then %q; the cacheable head was identical, so this reports a cache bust that did not happen", d1, d2)
	}
	if d1 == "" {
		t.Fatal("digest is empty with a system message present")
	}

	// A real change to the cacheable head MUST move the digest, or the field reports
	// "prefix stable" while every turn re-prefills.
	changed := []llm.Message{{Role: "system", Content: "<<<TRUST_BOUNDARY:stablekey>>>FIRMWARE v2"}, user}
	if got := systemHeadDigest(changed); got == d1 {
		t.Fatal("digest did not move when the cacheable head changed; a genuine cache bust would be invisible")
	}
}

// With no system message there is no cacheable head to fingerprint. An empty string says
// "nothing to report"; a fabricated digest would read as a stable prefix that does not exist.
func TestSystemHeadDigest_EmptyWithoutASystemMessage(t *testing.T) {
	if got := systemHeadDigest([]llm.Message{{Role: "user", Content: "hello"}}); got != "" {
		t.Fatalf("digest = %q, want empty when no system message is present", got)
	}
}
