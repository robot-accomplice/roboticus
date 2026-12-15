package llm

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDedup_CollapsesConcurrentCalls(t *testing.T) {
	d := NewDedup()

	var callCount atomic.Int32

	fn := func() (*Response, error) {
		callCount.Add(1)
		time.Sleep(50 * time.Millisecond)
		return &Response{Content: "hello"}, nil
	}

	var wg sync.WaitGroup
	results := make([]*Response, 10)
	errs := make([]error, 10)
	var sharedCount atomic.Int32

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var shared bool
			results[idx], shared, errs[idx] = d.Do(context.Background(), "same-key", fn)
			if shared {
				sharedCount.Add(1)
			}
		}(i)
	}

	wg.Wait()

	// Should have only called fn once.
	if callCount.Load() != 1 {
		t.Errorf("expected 1 call, got %d", callCount.Load())
	}

	// Every caller but the one that ran fn must report shared, so the turn trail can say that no
	// inference ran for it.
	if sharedCount.Load() != 9 {
		t.Errorf("expected 9 shared callers, got %d", sharedCount.Load())
	}

	// All results should be the same.
	for i := 0; i < 10; i++ {
		if errs[i] != nil {
			t.Errorf("result %d: unexpected error: %v", i, errs[i])
		}
		if results[i] == nil || results[i].Content != "hello" {
			t.Errorf("result %d: expected 'hello', got %v", i, results[i])
		}
	}
}

func TestDedup_DifferentKeysRunSeparately(t *testing.T) {
	d := NewDedup()

	var callCount atomic.Int32

	fn := func() (*Response, error) {
		callCount.Add(1)
		return &Response{Content: "ok"}, nil
	}

	_, _, _ = d.Do(context.Background(), "key-1", fn)
	_, _, _ = d.Do(context.Background(), "key-2", fn)

	if callCount.Load() != 2 {
		t.Errorf("different keys should run separately, got %d calls", callCount.Load())
	}
}

// A completed call must not be replayed to a later caller. The agent loop re-asks the model with
// the same request when the draft judge rejects a draft; a replayed answer turns that recovery
// pass into a no-op that returns the rejected draft again (loyd turn 7126b7c4, 2026-11-19: no
// model_attempt_started between retried_with_tools_live and self_adjudicated_retry_exhausted).
func TestDedup_SequentialCallAfterCompletionRunsAgain(t *testing.T) {
	d := NewDedup()

	var callCount atomic.Int32
	fn := func() (*Response, error) {
		n := callCount.Add(1)
		return &Response{Content: string(rune('0' + n))}, nil
	}

	first, _, _ := d.Do(context.Background(), "same-key", fn)
	second, shared, _ := d.Do(context.Background(), "same-key", fn)

	if callCount.Load() != 2 {
		t.Fatalf("sequential identical call was replayed from the finished one: %d provider calls, want 2", callCount.Load())
	}
	if shared {
		t.Fatal("sequential call reported shared; only a caller that joined an in-flight call is shared")
	}
	if first.Content == second.Content {
		t.Fatalf("second call returned the first call's response %q", first.Content)
	}
}

// A panic in the shared call must release its key. Before the fix the key stayed in flight, so
// every later identical request blocked until its context ended: one panic stalled that request
// for the life of the process.
func TestDedup_PanicReleasesTheKeyAndFailsWaiters(t *testing.T) {
	d := NewDedup()
	entered, release := make(chan struct{}), make(chan struct{})
	waiterErr := make(chan error, 1)

	go func() {
		defer func() { _ = recover() }()
		_, _, _ = d.Do(context.Background(), "k", func() (*Response, error) {
			close(entered)
			<-release
			panic("provider adapter bug")
		})
	}()
	<-entered
	go func() {
		_, _, err := d.Do(context.Background(), "k", func() (*Response, error) { return &Response{}, nil })
		waiterErr <- err
	}()
	// The waiter may join before the panic (it gets ErrDedupLeaderPanicked) or after the key is
	// released (it runs its own call). Either is correct; blocking forever is not.
	close(release)

	if err := <-waiterErr; err != nil && !errors.Is(err, ErrDedupLeaderPanicked) {
		t.Fatalf("waiter err = %v, want ErrDedupLeaderPanicked or a fresh result", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	resp, shared, err := d.Do(ctx, "k", func() (*Response, error) { return &Response{Content: "fresh"}, nil })
	if err != nil || shared || resp == nil || resp.Content != "fresh" {
		t.Fatalf("call after the panic: resp=%v shared=%v err=%v, want a fresh unshared result", resp, shared, err)
	}
}
