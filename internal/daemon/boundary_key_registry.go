package daemon

import (
	"fmt"
	"sync"

	"roboticus/internal/session"
)

// boundaryKeyRegistry keeps each session's per-session HMAC trust-boundary key alive ACROSS
// turns, IN MEMORY. The pipeline builds a fresh *session.Session every turn (NewSession), so
// the key sessionBoundaryKey installed was minted anew each turn — which made the signed
// system prompt's byte-0 <<<TRUST_BOUNDARY:HMAC>>> digest vary turn-to-turn and defeated the
// llama.cpp KV prefix cache (the dominant responsiveness lever: commit b9da29f2 stabilized
// the signed CONTENT; this stabilizes the KEY — both are required for the digest to be
// byte-stable and the prefix to cache).
//
// It restores the ORIGINAL per-session-not-per-turn intent documented on sessionBoundaryKey:
// the key is minted once per session id, cached in memory (NEVER on disk, preserving the
// injection-defense posture), reused for every later turn, and EVICTED when the session ends
// (wired to Store.OnSessionArchived) so a leaked boundary signature dies at the session
// boundary rather than surviving the whole process lifetime. Shared by the executor + stream
// adapters so both paths of a session sign with one key.
type boundaryKeyRegistry struct {
	mu   sync.Mutex
	keys map[string][]byte
}

func newBoundaryKeyRegistry() *boundaryKeyRegistry {
	return &boundaryKeyRegistry{keys: make(map[string][]byte)}
}

// keyFor returns the session's boundary key: the cached key for sess.ID if one exists
// (reused across the per-turn fresh *session.Session), else a freshly minted key cached under
// sess.ID for later turns. It installs the key on the passed session so the rest of the turn
// (prompt signing + output verification) uses it. Concurrency-safe. A nil registry or a
// session with no id falls back to a per-call mint (sessionBoundaryKey) — correct for
// non-cached callers (benchmarks) without special-casing them.
func (r *boundaryKeyRegistry) keyFor(sess *session.Session) ([]byte, error) {
	if r == nil || sess == nil || sess.ID == "" {
		return sessionBoundaryKey(sess)
	}
	r.mu.Lock()
	if key, ok := r.keys[sess.ID]; ok {
		r.mu.Unlock()
		sess.SetBoundaryKey(key)
		return key, nil
	}
	r.mu.Unlock()

	key, err := newBoundarySecret()
	if err != nil {
		return nil, fmt.Errorf("generate session trust-boundary key: %w", err)
	}
	r.mu.Lock()
	if existing, ok := r.keys[sess.ID]; ok {
		key = existing // a concurrent turn won the race; reuse the winner so the key stays byte-stable
	} else {
		r.keys[sess.ID] = key
	}
	r.mu.Unlock()
	sess.SetBoundaryKey(key)
	return key, nil
}

// evict drops a session's cached key when the session ends, so the key dies at the session
// boundary instead of surviving the process lifetime. Idempotent; nil-safe.
func (r *boundaryKeyRegistry) evict(sessionID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.keys, sessionID)
	r.mu.Unlock()
}
