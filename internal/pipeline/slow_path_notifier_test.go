// slow_path_notifier_test.go pins the v1.3.8 contract for the proactive
// slow-path user inform (feedback_failure_ux_inform_not_giveup): a slow but
// not-yet-failed turn must PROACTIVELY tell the user it is still working —
// never a silent wait that ends only in a post-hoc give-up.
//
// WHY each assertion exists (Rule 9 — encode intent: zero silent give-ups):
//   - A stage that crosses the liveness threshold fires EXACTLY ONE inform.
//     One, because the watchdog re-probes every interval during a long stage;
//     without the once-per-turn guard the user would be spammed. At least one,
//     because zero is the silent-wait give-up this feature exists to kill.
//   - The cold-start variant says the local model is WARMING UP. A cold bundled
//     model is legitimately slow on the first turn; mislabeling that as a stall
//     erodes the honest UX the operator demands.
//   - As the deadline approaches, the inform OFFERS to raise the limit. The
//     standing requirement is inform-during-countdown plus "raise the timeout?",
//     not a silent slide into a canned timeout failure.
//   - A nil notifier is a safe no-op. Tests and non-channel turns must not panic
//     or require wiring; the seam defaults off.

package pipeline

import (
	"context"
	"kopos/internal/pipeline/trace"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSlowPathNotifier records every Deliver call so the test can assert exactly
// what the user-facing seam emitted.
type fakeSlowPathNotifier struct {
	mu       sync.Mutex
	delivers []SlowPathInform
}

func (f *fakeSlowPathNotifier) Deliver(_ context.Context, inform SlowPathInform) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delivers = append(f.delivers, inform)
}

func (f *fakeSlowPathNotifier) calls() []SlowPathInform {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SlowPathInform(nil), f.delivers...)
}

func newTestPC() *pipelineContext {
	return &pipelineContext{
		input: Input{
			Platform: "telegram",
			ChatID:   "chat-1",
			SenderID: "sender-1",
			AgentID:  "agent-1",
		},
	}
}

// TestSlowPathInform_FiresExactlyOnce proves that repeated crossings of the
// liveness threshold (the watchdog re-probes every interval while a stage hangs)
// deliver exactly ONE user-facing inform. The first call is the anti-silence
// guarantee; the suppressed second call is the anti-spam guarantee.
func TestSlowPathInform_FiresExactlyOnce(t *testing.T) {
	notifier := &fakeSlowPathNotifier{}
	p := &Pipeline{slowPathNotifier: notifier}
	pc := newTestPC()

	// Simulate the watchdog firing on three successive probes of the same
	// long-running stage.
	p.slowPathInform(context.Background(), pc)
	p.slowPathInform(context.Background(), pc)
	p.slowPathInform(context.Background(), pc)

	calls := notifier.calls()
	if len(calls) != 1 {
		t.Fatalf("slow-path inform must fire exactly once per turn; got %d", len(calls))
	}
	got := calls[0]
	if got.Platform != "telegram" || got.ChatID != "chat-1" || got.SenderID != "sender-1" || got.AgentID != "agent-1" {
		t.Fatalf("inform must carry the turn's channel routing identity; got %+v", got)
	}
	if got.Message == "" {
		t.Fatal("inform message must be non-empty — silence is the failure this feature kills")
	}
}

// TestSlowPathInform_NilNotifierIsNoOp proves the seam defaults off: a turn with
// no notifier wired (tests, non-channel callers) must not panic and must deliver
// nothing. nil = safe no-op.
func TestSlowPathInform_NilNotifierIsNoOp(t *testing.T) {
	p := &Pipeline{slowPathNotifier: nil}
	pc := newTestPC()

	p.slowPathInform(context.Background(), pc) // must not panic

	if pc.slowPathInformed {
		// With no notifier there is nothing to fire; the once-guard should not be
		// consumed, so a later-wired notifier would still light up.
		t.Fatal("nil notifier must not consume the once-per-turn guard")
	}
}

// TestSlowPathInform_DeadlineNearOffersToRaiseLimit proves that when the per-turn
// deadline is within the inform window, the user is offered to keep going / raise
// the limit — the inform-during-countdown affordance, not a silent slide into a
// canned timeout give-up.
func TestSlowPathInform_DeadlineNearOffersToRaiseLimit(t *testing.T) {
	notifier := &fakeSlowPathNotifier{}
	p := &Pipeline{slowPathNotifier: notifier}
	pc := newTestPC()

	ctx, cancel := context.WithTimeout(context.Background(), slowPathDeadlineWindow/2)
	defer cancel()

	p.slowPathInform(ctx, pc)

	calls := notifier.calls()
	if len(calls) != 1 {
		t.Fatalf("expected one inform; got %d", len(calls))
	}
	if !containsRaiseLimitOffer(calls[0].Message) {
		t.Fatalf("near the deadline the inform must offer to raise the limit; got %q", calls[0].Message)
	}
}

// TestSlowPathInform_NoDeadlineOmitsRaiseLimitOffer proves the converse: a turn
// with no context deadline (ample time) gets the plain "still working" notice
// without the raise-limit affordance, so we don't cry wolf about a limit that
// isn't close.
func TestSlowPathInform_NoDeadlineOmitsRaiseLimitOffer(t *testing.T) {
	notifier := &fakeSlowPathNotifier{}
	p := &Pipeline{slowPathNotifier: notifier}
	pc := newTestPC()

	p.slowPathInform(context.Background(), pc) // no deadline on ctx

	calls := notifier.calls()
	if len(calls) != 1 {
		t.Fatalf("expected one inform; got %d", len(calls))
	}
	if containsRaiseLimitOffer(calls[0].Message) {
		t.Fatalf("with no deadline the inform must NOT offer to raise the limit; got %q", calls[0].Message)
	}
}

// TestSlowPathInformMessage_PoolContract pins the whole phrase pool: every cold-start
// phrase must say the model is WARMING UP (loading, not stalled); every steady-state
// phrase must NOT claim a cold start; NO phrase may use an em-dash (operator hard
// rule); the deadline-near variant appends the raise-limit affordance and the plain
// variant never does; and the steady-state pool must offer real variety so a session
// of slow turns does not repeat one canned line (the operator directive that
// motivated the pool). Iterating the whole pool proves the contract for every phrase.
func TestSlowPathInformMessage_PoolContract(t *testing.T) {
	for i := 0; i <= len(slowPathPhrases)+len(slowPathColdPhrases); i++ {
		cold := slowPathInformMessage(true, false, i)
		if !containsFold(cold, "warming up") {
			t.Fatalf("cold-start phrase %d must say the model is warming up; got %q", i, cold)
		}
		warm := slowPathInformMessage(false, false, i)
		if containsFold(warm, "warming up") {
			t.Fatalf("steady-state phrase %d must not claim a cold start; got %q", i, warm)
		}
		if strings.ContainsRune(cold, '—') || strings.ContainsRune(warm, '—') {
			t.Fatalf("slow-path phrase %d must not use an em-dash; cold=%q warm=%q", i, cold, warm)
		}
		if near := slowPathInformMessage(false, true, i); !containsRaiseLimitOffer(near) {
			t.Fatalf("deadline-near phrase %d must offer to raise the limit; got %q", i, near)
		}
		if containsRaiseLimitOffer(warm) {
			t.Fatalf("steady-state phrase %d must NOT offer the limit without a deadline; got %q", i, warm)
		}
	}
	// Variety: distinct indices yield distinct steady-state phrasing, so the operator
	// does not see one canned line repeated every slow turn.
	seen := map[string]bool{}
	for i := 0; i < len(slowPathPhrases); i++ {
		seen[slowPathInformMessage(false, false, i)] = true
	}
	if len(seen) < 10 {
		t.Fatalf("steady-state pool must offer real variety; only %d distinct phrases", len(seen))
	}
}

// TestRunStageWatchdog_FiresInformOnThresholdCrossing exercises the REAL watchdog
// goroutine: a span backdated past the liveness threshold must drive a user-facing
// inform through the notifier. This proves the watchdog actually CALLS the seam at
// the crossing — not just that the seam works in isolation. The watchdog probes
// immediately on entry, so a span already past threshold is caught at once (no
// probe-interval wait).
func TestRunStageWatchdog_FiresInformOnThresholdCrossing(t *testing.T) {
	notifier := &fakeSlowPathNotifier{}
	p := &Pipeline{slowPathNotifier: notifier}

	pc := newTestPC()
	pc.tr = trace.NewTraceRecorder()
	pc.tr.BeginSpan("stage_inference")
	// Backdate the span start so CurrentSpan().Duration is already past the
	// threshold on the first (immediate) probe — no wall-clock wait.
	pc.tr.BackdateCurrentSpanForTest(stageLivenessThreshold + time.Second)

	done := make(chan struct{})
	go p.runStageWatchdog(context.Background(), pc, done)

	deadline := time.After(2 * time.Second)
	for len(notifier.calls()) < 1 {
		select {
		case <-deadline:
			close(done)
			t.Fatal("watchdog did not fire a user-facing inform after the stage crossed the threshold")
		case <-time.After(10 * time.Millisecond):
		}
	}
	close(done)

	if got := len(notifier.calls()); got != 1 {
		t.Fatalf("watchdog must fire exactly one inform per turn even across repeated probes; got %d", got)
	}
}

func containsRaiseLimitOffer(msg string) bool {
	return containsFold(msg, "raise the limit")
}

func containsFold(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

// The slow-path interstitial is deduped per CONVERSATION, not per turn (#27): consecutive
// slow turns in one session must not repeat "still working". markSlowPathInformed is the
// session-scoped guard — first time true (deliver), thereafter false — bounded so a long
// daemon can't leak.
func TestSlowPathInform_SessionScopedDedup(t *testing.T) {
	p := &Pipeline{}

	// First slow turn in session s1 delivers; a later slow turn in s1 does not.
	if !p.markSlowPathInformed("s1") {
		t.Fatal("first slow turn in a session must deliver the interstitial")
	}
	if p.markSlowPathInformed("s1") {
		t.Fatal("a later slow turn in the same session must NOT repeat the interstitial")
	}
	// A different session is independent.
	if !p.markSlowPathInformed("s2") {
		t.Fatal("a different session must get its own first interstitial")
	}
	// No session id falls back to deliver (the per-turn guard still prevents intra-turn spam).
	if !p.markSlowPathInformed("") {
		t.Fatal("an empty session id must not suppress delivery")
	}

	// Bounded: past the cap the set resets rather than growing unbounded.
	for i := 0; i < slowPathSessionsCap+10; i++ {
		p.markSlowPathInformed("cap-" + strconv.Itoa(i))
	}
	if len(p.slowPathSessions) > slowPathSessionsCap {
		t.Fatalf("dedup set must stay bounded at %d, got %d", slowPathSessionsCap, len(p.slowPathSessions))
	}
}
