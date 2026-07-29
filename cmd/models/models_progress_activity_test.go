package models

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

// A non-terminal writer must receive NO animation frames.
//
// Encodes WHY: exercise output is routinely piped to a file or captured in CI. A
// spinner redrawing into that stream would bury the result rows under carriage
// returns and padding, which is worse than showing no progress at all.
func TestExerciseActivity_SilentOnNonTerminal(t *testing.T) {
	var buf bytes.Buffer
	a := startExerciseActivity(&buf, 35)
	t.Cleanup(a.Stop)

	var rows []string
	a.WithRowWrite(func() { rows = append(rows, "row") })

	if buf.Len() != 0 {
		t.Fatalf("wrote %q to a non-terminal writer; piped output must stay clean", buf.String())
	}
	if len(rows) != 1 {
		t.Fatalf("the row callback ran %d times, want 1: suppressing the animation must "+
			"never suppress the result rows", len(rows))
	}
}

// The indicator must never hold a partial line across a row write.
//
// Encodes WHY: rows render from a local lane and N cloud lanes concurrently, and
// an earlier design that printed a prefix and closed it later let one lane close
// another lane's line, cross-wiring the label with the response. Row writes are
// therefore serialized through the indicator, and this exercises that under
// concurrency so the race detector can see it.
func TestExerciseActivity_RowWritesAreSerialized(t *testing.T) {
	var buf bytes.Buffer
	a := startExerciseActivity(&buf, 100)
	t.Cleanup(a.Stop)

	var mu sync.Mutex
	var order []int
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.WithRowWrite(func() {
				mu.Lock()
				order = append(order, i)
				mu.Unlock()
			})
		}()
	}
	wg.Wait()

	if len(order) != 50 {
		t.Fatalf("recorded %d row writes, want 50", len(order))
	}
	if strings.Contains(buf.String(), "\r") {
		t.Fatalf("a non-terminal writer received cursor control: %q", buf.String())
	}
}

// Stop must be safe when nothing was ever started, because the render callback is
// nil-safe by design and the run may end before any row is scored.
func TestExerciseActivity_NilIsSafe(t *testing.T) {
	var a *exerciseActivity
	called := false
	a.WithRowWrite(func() { called = true })
	a.Stop()
	if !called {
		t.Fatal("a nil indicator must still run the row write")
	}
}
