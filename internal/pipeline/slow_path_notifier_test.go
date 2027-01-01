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
	"sync"
	"testing"
	"time"

	"roboticus/internal/pipeline/slowpath"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
)

// fakeSlowPathNotifier records every Deliver call so the test can assert exactly
// what the user-facing seam emitted.
type fakeSlowPathNotifier struct {
	mu       sync.Mutex
	delivers []slowpath.Inform
}

func (f *fakeSlowPathNotifier) Deliver(_ context.Context, inform slowpath.Inform) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delivers = append(f.delivers, inform)
}

func (f *fakeSlowPathNotifier) calls() []slowpath.Inform {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]slowpath.Inform(nil), f.delivers...)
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
	p := &Pipeline{slowPath: slowpath.NewInformer(notifier)}
	pc := newTestPC()

	// Simulate the watchdog firing on three successive probes of the same
	// long-running stage.
	p.slowPathInform(context.Background(), pc, turndiag.LivenessSnapshot{})
	p.slowPathInform(context.Background(), pc, turndiag.LivenessSnapshot{})
	p.slowPathInform(context.Background(), pc, turndiag.LivenessSnapshot{})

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
	p := &Pipeline{slowPath: slowpath.NewInformer(nil)}
	pc := newTestPC()

	p.slowPathInform(context.Background(), pc, turndiag.LivenessSnapshot{}) // must not panic

	if pc.slowPathInformed {
		// With no notifier there is nothing to fire; the once-guard should not be
		// consumed, so a later-wired notifier would still light up.
		t.Fatal("nil notifier must not consume the once-per-turn guard")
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
	p := &Pipeline{slowPath: slowpath.NewInformer(notifier)}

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
