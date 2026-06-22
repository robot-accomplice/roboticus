package channel

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// PendingTestWindow is how long an awaiting round-trip channel test stays open
// before it expires to "timeout". The operator gets a reasonable window to reply
// from their phone; past it, an inbound message is treated as ordinary traffic
// and no longer counts as a confirmation of this test.
const PendingTestWindow = 5 * time.Minute

// PendingTestStatus is the lifecycle state of an in-flight round-trip channel test.
type PendingTestStatus string

const (
	// TestAwaiting: a test message was sent; we are waiting for the operator's reply.
	TestAwaiting PendingTestStatus = "awaiting"
	// TestConfirmed: a matching inbound message arrived inside the window.
	TestConfirmed PendingTestStatus = "confirmed"
	// TestCancelled: the operator pressed Cancel before a reply arrived.
	TestCancelled PendingTestStatus = "cancelled"
	// TestTimeout: the window elapsed with no reply.
	TestTimeout PendingTestStatus = "timeout"
)

// PendingTest is a single in-flight (or recently-finished) round-trip test. Every
// field is a value type so a copy handed out by Snapshot shares no pointer with the
// registry's internal map: callers can read it without synchronization. Confirmed
// reports whether ConfirmedAt is meaningful (a value time.Time has no nil to test).
type PendingTest struct {
	Token       string            `json:"token"`
	Platform    string            `json:"platform"`
	Recipient   string            `json:"recipient"`
	Status      PendingTestStatus `json:"status"`
	StartedAt   time.Time         `json:"started_at"`
	Confirmed   bool              `json:"confirmed,omitempty"`
	ConfirmedAt time.Time         `json:"confirmed_at,omitempty"`
}

// PendingTestRegistry tracks round-trip channel tests keyed by platform so the
// async "Test" button can: (1) register an awaiting test on send, (2) let the
// inbound poll loop confirm it observationally when the operator replies, and
// (3) let the dashboard cancel it. It is concurrency-safe (one mutex guards the
// whole map; every method takes and releases it, holding no lock across I/O), so
// the sender goroutine, the PollAll goroutine, and WS-control goroutines can all
// touch it without a data race. Bounded by the (small, fixed) set of platforms:
// at most one live test per platform, replaced on re-test.
type PendingTestRegistry struct {
	mu     sync.Mutex
	byPlat map[string]PendingTest
}

// NewPendingTestRegistry returns an empty registry.
func NewPendingTestRegistry() *PendingTestRegistry {
	return &PendingTestRegistry{byPlat: make(map[string]PendingTest)}
}

// NewToken returns a short random hex token used to tag a test message so the
// operator (and a bonus content match) can see which test a reply confirms.
func NewToken() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		// rand.Read failing is effectively impossible; fall back to a time-based
		// tag rather than panicking inside a UI action.
		return "t" + time.Now().UTC().Format("150405")
	}
	return hex.EncodeToString(b[:])
}

// Register records (or replaces) an awaiting test for the platform. Re-testing a
// platform supersedes any prior test for it, which is the intent: the newest
// "Test" click is the one the operator is watching.
func (r *PendingTestRegistry) Register(platform, recipient, token string) PendingTest {
	if r == nil {
		return PendingTest{}
	}
	pt := PendingTest{
		Token:     token,
		Platform:  platform,
		Recipient: recipient,
		Status:    TestAwaiting,
		StartedAt: time.Now(),
	}
	r.mu.Lock()
	r.byPlat[platform] = pt
	r.mu.Unlock()
	return pt
}

// Cancel marks the platform's awaiting test as cancelled. Returns true if there
// was an awaiting test to cancel (so the caller can report unknown/no-op honestly).
func (r *PendingTestRegistry) Cancel(platform string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pt, ok := r.byPlat[platform]
	if !ok || pt.Status != TestAwaiting {
		return false
	}
	pt.Status = TestCancelled
	r.byPlat[platform] = pt
	return true
}

// Correlate is called for every inbound message. When there is an awaiting test
// on the same platform from the same recipient within the window, it marks that
// test confirmed and returns true. It NEVER consumes or alters the message: the
// caller still delivers it to the pipeline. Recipient + platform + window is the
// primary signal; a token-in-content match is accepted as a bonus even if the
// recipient string does not line up (some adapters normalize sender ids).
func (r *PendingTestRegistry) Correlate(msg InboundMessage) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pt, ok := r.byPlat[msg.Platform]
	if !ok || pt.Status != TestAwaiting {
		return false
	}
	if time.Since(pt.StartedAt) > PendingTestWindow {
		pt.Status = TestTimeout
		r.byPlat[msg.Platform] = pt
		return false
	}
	if !testReplyMatches(pt, msg) {
		return false
	}
	pt.Status = TestConfirmed
	pt.Confirmed = true
	pt.ConfirmedAt = time.Now()
	r.byPlat[msg.Platform] = pt
	return true
}

// testReplyMatches decides whether an inbound message confirms the pending test.
// Primary: same sender as the test recipient. Bonus: the message body carries the
// test token (covers adapters whose inbound sender id differs from the outbound
// recipient id).
func testReplyMatches(pt PendingTest, msg InboundMessage) bool {
	if pt.Recipient != "" {
		if strings.EqualFold(strings.TrimSpace(msg.SenderID), strings.TrimSpace(pt.Recipient)) {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(msg.ChatID), strings.TrimSpace(pt.Recipient)) {
			return true
		}
	}
	if pt.Token != "" && strings.Contains(msg.Content, pt.Token) {
		return true
	}
	return false
}

// ExpireStale walks the registry and downgrades any awaiting test past the window
// to timeout. PollAll calls it each tick so a test the operator never replied to
// resolves on its own (instead of sitting "awaiting" forever). Returns true if it
// changed any state, so the caller can push a fresh snapshot.
func (r *PendingTestRegistry) ExpireStale() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for platform, pt := range r.byPlat {
		if pt.Status == TestAwaiting && time.Since(pt.StartedAt) > PendingTestWindow {
			pt.Status = TestTimeout
			r.byPlat[platform] = pt
			changed = true
		}
	}
	return changed
}

// Snapshot returns a copy of all known tests, keyed by platform, for the channels
// dashboard snapshot. The returned map is freshly allocated; the caller owns it.
func (r *PendingTestRegistry) Snapshot() map[string]PendingTest {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]PendingTest, len(r.byPlat))
	for k, v := range r.byPlat {
		out[k] = v
	}
	return out
}
