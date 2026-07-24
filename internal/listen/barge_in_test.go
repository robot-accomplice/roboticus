package listen

import (
	"context"
	"sync"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
)

// bargeInDispatcher stands in for the real pipeline under the shared TurnCanceller. Each dispatched
// turn registers a cancel keyed by its turn id (exactly as the pipeline's Run does), then blocks. On
// the quiesce path it returns when cancelled; on the incident path it ignores the cancel and stays
// "unreaped" until the test releases it, so the session's quiesce wait times out. Every step is
// recorded so the strict barge-in order can be asserted.
type bargeInDispatcher struct {
	canceller  *pipeline.TurnCanceller
	quiesce    bool // true: return on cancel (reaped); false: ignore cancel (unreaped incident)
	release    chan struct{}
	mu         sync.Mutex
	events     []string
	dispatched []string
}

func newBargeInDispatcher(c *pipeline.TurnCanceller, quiesce bool) *bargeInDispatcher {
	return &bargeInDispatcher{canceller: c, quiesce: quiesce, release: make(chan struct{})}
}

func (d *bargeInDispatcher) dispatch(ctx context.Context, in pipeline.Input) error {
	d.record("dispatch:" + in.TurnID)
	d.mu.Lock()
	d.dispatched = append(d.dispatched, in.TurnID)
	d.mu.Unlock()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.canceller.Register(in.TurnID, func() {
		d.record("cancel:" + in.TurnID)
		cancel()
	})
	defer d.canceller.Clear(in.TurnID)

	if d.quiesce {
		<-runCtx.Done()
		d.record("returned:" + in.TurnID)
		return runCtx.Err()
	}
	// Incident: the cancel fires but this turn never reaps. Block until the test releases it, so the
	// session observes a cancel that did not quiesce within its deadline.
	select {
	case <-d.release:
	case <-ctx.Done():
	}
	d.record("returned:" + in.TurnID)
	return nil
}

func (d *bargeInDispatcher) record(e string) {
	d.mu.Lock()
	d.events = append(d.events, e)
	d.mu.Unlock()
}

func (d *bargeInDispatcher) snapshot() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.events...)
}

func (d *bargeInDispatcher) dispatchCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.dispatched)
}

// twoUtterances yields two complete wake utterances back to back: each is a voiced run closed by
// trailing silence, so the segmenter emits two segments and the session sees two wake hits.
func twoUtterances() [][]byte {
	one := scriptedUtterance()
	return append(append([][]byte(nil), one...), one...)
}

// A second utterance arriving while a turn is in flight interrupts it in the STRICT recovered order:
// the session cancels the in-flight turn, waits for it to quiesce, and only THEN dispatches the
// second. The event log pins that order; a session that dispatched the second turn before the first
// returned would interleave the events.
func TestSession_BargeInCancelsInFlightThenDispatchesNextInOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	canceller := pipeline.NewTurnCanceller()
	disp := newBargeInDispatcher(canceller, true)
	cfg := testSessionConfig()
	sess := NewSession(cfg, Deps{
		Provider:    &scriptedProvider{frames: twoUtterances()},
		Transcriber: &fakeTranscriber{text: "hey robot what is the weather"},
		Core:        core.DefaultConfig(),
		Dispatch:    disp.dispatch,
		Canceller:   canceller,
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()

	waitFor(t, "both turns to be dispatched with the first cancelled between them", func() bool {
		return disp.dispatchCount() == 2
	})
	cancel()
	<-done

	ev := disp.snapshot()
	// Two distinct turn ids were dispatched: the session pre-mints a turn id per utterance so it can
	// name the one to cancel.
	if disp.dispatched[0] == disp.dispatched[1] || disp.dispatched[0] == "" {
		t.Fatalf("each utterance must carry its own pre-minted turn id, got %v", disp.dispatched)
	}
	first, second := disp.dispatched[0], disp.dispatched[1]
	want := []string{"dispatch:" + first, "cancel:" + first, "returned:" + first, "dispatch:" + second}
	if !hasOrderedPrefix(ev, want) {
		t.Fatalf("barge-in must run cancel -> quiesce -> accept-next in order.\n got:  %v\n want prefix: %v", ev, want)
	}
}

// A cancel that does not quiesce within the deadline is an incident: the session REFUSES the second
// barge-in rather than stacking a turn behind an unreaped first, and surfaces the refusal. The stuck
// turn is never joined by a second dispatch.
func TestSession_BargeInRefusesWhenTheInFlightTurnDoesNotQuiesce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	canceller := pipeline.NewTurnCanceller()
	disp := newBargeInDispatcher(canceller, false) // the first turn ignores its cancel: unreaped
	var refusedMu sync.Mutex
	var refused []string
	cfg := testSessionConfig()
	cfg.QuiesceTimeout = 20 * time.Millisecond // a bounded wait; the stuck turn never returns within it
	sess := NewSession(cfg, Deps{
		Provider:    &scriptedProvider{frames: twoUtterances()},
		Transcriber: &fakeTranscriber{text: "hey robot what is the weather"},
		Core:        core.DefaultConfig(),
		Dispatch:    disp.dispatch,
		Canceller:   canceller,
		OnBargeInRefused: func(turnID string) {
			refusedMu.Lock()
			refused = append(refused, turnID)
			refusedMu.Unlock()
		},
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()

	waitFor(t, "the barge-in to be refused after the in-flight turn failed to quiesce", func() bool {
		refusedMu.Lock()
		defer refusedMu.Unlock()
		return len(refused) == 1
	})

	// The refused turn is the FIRST one, the one that would not reap. The second was never dispatched:
	// the session refused rather than stacking it behind the unreaped first.
	if disp.dispatchCount() != 1 {
		t.Fatalf("a refused barge-in must not dispatch the second turn; dispatched %d", disp.dispatchCount())
	}
	refusedMu.Lock()
	if refused[0] != disp.dispatched[0] {
		t.Errorf("the refusal must name the in-flight turn that did not quiesce, got %q want %q", refused[0], disp.dispatched[0])
	}
	refusedMu.Unlock()

	close(disp.release) // let the stuck turn's goroutine exit cleanly
	cancel()
	<-done
}

// hasOrderedPrefix reports whether want appears as a subsequence-in-order at the start of got: every
// element of want is present in got in the given relative order (other events may interleave after
// each match). It is the right check for a strict-order assertion that tolerates unrelated log lines.
func hasOrderedPrefix(got, want []string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}
