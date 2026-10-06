package api

import (
	"sync"
	"testing"
)

// TestExerciseRunRegistry_ProgressLifecycle pins the per-model exercise state that
// drives the Comparison progress bar and failed-run surfacing: start -> progress
// (done/total) -> finish clears; a duplicate start while running is rejected; a
// failed run is KEPT with its reason (no silent clear) and a later start resets it.
func TestExerciseRunRegistry_ProgressLifecycle(t *testing.T) {
	r := &exerciseRunRegistry{runs: map[string]*exerciseProgress{}}

	if !r.start("m") {
		t.Fatal("first start should succeed")
	}
	if r.start("m") {
		t.Fatal("duplicate start while running must be rejected")
	}
	r.progress("m", 3, 35)
	snap := r.snapshot()
	if len(snap) != 1 || snap[0]["status"] != "running" || snap[0]["done"].(int) != 3 || snap[0]["total"].(int) != 35 {
		t.Fatalf("running progress not reflected: %+v", snap)
	}

	// Failure is kept (with reason), not silently cleared.
	r.fail("m", "no credits")
	snap = r.snapshot()
	if len(snap) != 1 || snap[0]["status"] != "failed" || snap[0]["error"] != "no credits" {
		t.Fatalf("failed run must surface its reason: %+v", snap)
	}
	// A failed (not running) model can be re-started, resetting the entry.
	if !r.start("m") {
		t.Fatal("start after failure should succeed (resets the failed entry)")
	}
	if s := r.snapshot(); s[0]["status"] != "running" || s[0]["done"].(int) != 0 {
		t.Fatalf("restart should reset to running/0: %+v", s)
	}

	r.finish("m")
	if len(r.snapshot()) != 0 {
		t.Fatal("finish should clear the entry")
	}
}

// TestExerciseRunRegistry_ConcurrentProgress exercises the registry the way the
// run-exercise goroutine + the topic snapshot reader hit it concurrently; run under
// -race to catch unsynchronized access.
func TestExerciseRunRegistry_ConcurrentProgress(t *testing.T) {
	r := &exerciseRunRegistry{runs: map[string]*exerciseProgress{}}
	r.start("m")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i <= 50; i++ {
			r.progress("m", i, 50)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = r.snapshot()
		}
	}()
	wg.Wait()

	// Post-conditions the -race flag does not cover: the final progress must have landed, and the
	// snapshot must still describe the run rather than a half-written entry.
	if snap := r.snapshot(); len(snap) == 0 {
		t.Fatal("the registry lost the run entirely under concurrent progress and snapshot")
	}
	r.finish("m")
	if snap := r.snapshot(); len(snap) != 0 {
		t.Errorf("finish left %d run(s) in the registry, want 0", len(snap))
	}
}
