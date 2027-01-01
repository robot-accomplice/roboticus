package api

// v1.4.0 ADVERSARIAL point-tests (release gate). Written by the Adversarial swarm role to BREAK
// the model-download cancel/queue guards before release. The registry is process-global and
// mutex-guarded; these tests hammer the concurrency/edge surface (cancel-nonexistent,
// double-cancel, queue overflow, cancel-races-completion) and assert no panic, no double-drain,
// no leaked slot. A RED here is a release BLOCKER. Touches no production code.

import (
	"sync"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// freshRegistry returns an isolated registry so tests don't contend the process-global one.
func freshRegistry() *chatDownloadRegistry { return &chatDownloadRegistry{} }

// ATTACK 3 — cancel a download that was never started: must return false (honest no-op), never
// panic on a nil cancel func.
func TestAdversary_CancelNonexistentDownload_NoPanic(t *testing.T) {
	r := freshRegistry()
	if r.cancelActive() {
		t.Fatal("BLOCKER: cancelActive reported success with no active download")
	}
}

// ATTACK 3b — double-cancel: the second cancel of an already-canceled download must be a false
// no-op, not a re-invocation of a stale cancel func or a panic.
func TestAdversary_DoubleCancel_SecondIsNoOp(t *testing.T) {
	r := freshRegistry()
	if !r.start("repo", "file.gguf") {
		t.Fatal("start failed")
	}
	invocations := 0
	r.setCancel(func() { invocations++ })

	if !r.cancelActive() {
		t.Fatal("first cancel should succeed")
	}
	if r.cancelActive() {
		t.Fatal("BLOCKER: second cancel reported success on an already-canceled download")
	}
	if invocations != 1 {
		t.Fatalf("BLOCKER: cancel func invoked %d times (double-drain risk), want exactly 1", invocations)
	}
}

// ATTACK 3c — queue overflow / hammering: enqueue many items concurrently, then drain them all.
// dequeue must return each exactly once (no double-drain, no dropped item, no panic) and end
// empty. The 1-based positions returned by enqueue must be unique and cover 1..N.
func TestAdversary_QueueHammer_NoDoubleDrainNoLoss(t *testing.T) {
	r := freshRegistry()
	const n = 500
	var wg sync.WaitGroup
	seenPos := make([]int, n+1)
	var posMu sync.Mutex
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			spec := llm.GGUFSpec{Repo: "r", File: "f"}
			pos := r.enqueue(spec, core.GGUFSpecConfig{})
			posMu.Lock()
			if pos >= 1 && pos <= n {
				seenPos[pos]++
			}
			posMu.Unlock()
		}(i)
	}
	wg.Wait()

	// Every position 1..n handed out exactly once (mutex-serialized append).
	for p := 1; p <= n; p++ {
		if seenPos[p] != 1 {
			t.Fatalf("BLOCKER: queue position %d handed out %d times (want 1) — enqueue not serialized", p, seenPos[p])
		}
	}

	// Drain concurrently: each item dequeued at most once, exactly n total.
	drained := 0
	var drainMu sync.Mutex
	var dwg sync.WaitGroup
	for i := 0; i < n+50; i++ { // over-subscribe drainers to race the empty check
		dwg.Add(1)
		go func() {
			defer dwg.Done()
			if _, ok := r.dequeue(); ok {
				drainMu.Lock()
				drained++
				drainMu.Unlock()
			}
		}()
	}
	dwg.Wait()
	if drained != n {
		t.Fatalf("BLOCKER: drained %d items, want %d (double-drain or loss)", drained, n)
	}
	if _, ok := r.dequeue(); ok {
		t.Fatal("BLOCKER: queue not empty after full drain")
	}
}

// ATTACK 3d — cancel racing completion: many goroutines cancel while others drive the download to
// a terminal state (done/fail). The registry must never panic and must converge to a single
// terminal state (not "downloading"); cancelActive must be false once terminal.
func TestAdversary_CancelRacesCompletion_NoPanicSingleTerminal(t *testing.T) {
	for iter := 0; iter < 200; iter++ {
		r := freshRegistry()
		if !r.start("repo", "file.gguf") {
			t.Fatal("start failed")
		}
		r.setCancel(func() {})
		var wg sync.WaitGroup
		// Racers: cancel, done, fail, progress — all hammering the same registry.
		for _, fn := range []func(){
			func() { r.cancelActive() },
			func() { r.done() },
			func() { r.fail("boom") },
			func() { r.progress(50) },
			func() { r.cancelActive() },
			func() { _ = r.snapshot() },
			func() { _ = r.active() },
		} {
			wg.Add(1)
			go func(f func()) { defer wg.Done(); f() }(fn)
		}
		wg.Wait()

		// Must have converged to a terminal state (not still "downloading"): a lingering
		// "downloading" after done/fail ran would strand the single install slot forever.
		snap := r.snapshot()
		if snap == nil {
			t.Fatal("BLOCKER: snapshot nil after start")
		}
		status, _ := snap["status"].(string)
		if status != "done" && status != "failed" && status != "cancelled" {
			t.Fatalf("BLOCKER: registry stranded in non-terminal state %q after done/fail/cancel race", status)
		}
		if r.active() {
			t.Fatal("BLOCKER: registry still reports active after a terminal race")
		}
	}
}
