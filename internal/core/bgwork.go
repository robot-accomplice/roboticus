package core

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
)

// BackgroundWorker provides a bounded, context-aware pool for fire-and-forget work.
//
// Follows the orDone pattern from "Concurrency in Go": every goroutine's lifetime
// is tied to a context. When the context is cancelled, new submissions are rejected
// and running tasks receive the cancelled context — they should check ctx.Err()
// and exit promptly.
//
// All background goroutines should be submitted here instead of bare `go func()`.
// This ensures:
//   - Bounded concurrency (semaphore)
//   - Panic recovery (defer/recover)
//   - Clean shutdown (Drain waits or context cancellation drops)
//   - No goroutine leaks (every goroutine has a termination path)
type BackgroundWorker struct {
	wg    sync.WaitGroup
	queue chan backgroundTask
	ctx   context.Context
	// draining is set at the TOP of Drain, before wg.Wait begins.
	//
	// Submit's ctx check is not sufficient on its own: Drain deliberately cancels AFTER
	// waiting (so in-flight tasks are not aborted), so throughout the entire drain window
	// the context is still live and Submit would proceed to wg.Add against a running
	// wg.Wait -- which the runtime panics on ("WaitGroup is reused before previous Wait has
	// returned"). That panic is thrown inside a bare goroutine, so it is unrecoverable and
	// takes the process down mid-Stop, skipping MCP.CloseAll, Browser.Stop, store.Close and
	// RemovePIDFile. The daemon guards its OWN WaitGroup against exactly this with a
	// stopping flag; bgWorker had no equivalent.
	draining atomic.Bool
	cancel   context.CancelFunc
}

type backgroundTask struct {
	name string
	fn   func(ctx context.Context)
}

// NewBackgroundWorker creates a worker pool with the given concurrency limit.
// Uses an internal context — call Drain() to stop accepting work and wait.
func NewBackgroundWorker(maxConcurrency int) *BackgroundWorker {
	return NewBackgroundWorkerWithContext(context.Background(), maxConcurrency)
}

// NewBackgroundWorkerWithContext creates a worker pool tied to the given context.
//
// This is the preferred constructor for tests: pass a test-scoped context so that
// worker goroutines are cancelled when the test ends. This prevents the TempDir
// cleanup race where background goroutines write to a deleted SQLite file.
//
//	ctx, cancel := context.WithCancel(context.Background())
//	defer cancel()
//	bgw := core.NewBackgroundWorkerWithContext(ctx, 4)
//
// Or in Go 1.24+ tests:
//
//	bgw := core.NewBackgroundWorkerWithContext(t.Context(), 4)
func NewBackgroundWorkerWithContext(parent context.Context, maxConcurrency int) *BackgroundWorker {
	if maxConcurrency < 1 {
		maxConcurrency = 16
	}
	// Rooted in the parent, deliberately: shutdown cancellation MUST reach in-flight work.
	// That is the previous premortem's finding and it still holds.
	//
	// The v1.7.0 premortem found the other half — Stop() cancelled BEFORE draining, so every
	// worker exited the instant cancel fired and Drain became dead code. Detaching this
	// context from the parent would fix that and silently re-break the first finding, so the
	// repair belongs in Stop()'s ORDERING (drain, then cancel), not here. See
	// daemon_lifecycle.go.
	ctx, cancel := context.WithCancel(parent)
	w := &BackgroundWorker{
		queue:  make(chan backgroundTask, maxConcurrency*256),
		ctx:    ctx,
		cancel: cancel,
	}
	for range maxConcurrency {
		go w.work()
	}
	return w
}

// Submit enqueues a function for background execution.
//
// orDone pattern: if the worker's context is cancelled at any point (before
// submission, while waiting for a semaphore slot, or after acquiring one),
// the task is dropped. Running tasks receive the cancelled context and should
// check ctx.Err() to exit early.
//
// Backpressure: submissions enter a bounded queue owned by the worker. If the
// queue is full, the task is rejected with a warning instead of running on the
// caller's goroutine. Channel listeners and other ingress loops must not inherit
// background task latency under saturation.
func (w *BackgroundWorker) Submit(name string, fn func(ctx context.Context)) {
	// orDone: reject immediately if context is already cancelled.
	select {
	case <-w.ctx.Done():
		log.Debug().Str("task", name).Msg("background worker cancelled, dropping task")
		return
	default:
	}
	// A drain in progress has not cancelled the context yet (Drain cancels last, on
	// purpose), so this is the only thing standing between Submit and an Add-after-Wait
	// panic. See the field comment.
	if w.draining.Load() {
		log.Debug().Str("task", name).Msg("background worker draining, dropping task")
		return
	}

	w.wg.Add(1)
	select {
	case w.queue <- backgroundTask{name: name, fn: fn}:
	case <-w.ctx.Done():
		w.wg.Done()
		log.Warn().Str("task", name).Msg("background task DROPPED before enqueue: the worker is shut down. If this names an inbound message, it was already taken off the wire and is now lost.")
	default:
		w.wg.Done()
		log.Warn().Str("task", name).Msg("background worker queue full, dropping task")
	}
}

func (w *BackgroundWorker) work() {
	for {
		select {
		case task := <-w.queue:
			w.run(task)
		case <-w.ctx.Done():
			w.dropQueuedTasks()
			return
		}
	}
}

func (w *BackgroundWorker) run(task backgroundTask) {
	defer w.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			log.Error().Str("task", task.name).Interface("panic", r).Msg("background task panicked")
		}
	}()
	select {
	case <-w.ctx.Done():
		log.Warn().Str("task", task.name).Msg("background task DROPPED before execution: queued work discarded at shutdown.")
		return
	default:
	}
	task.fn(w.ctx)
}

func (w *BackgroundWorker) dropQueuedTasks() {
	for {
		select {
		case task := <-w.queue:
			w.wg.Done()
			log.Debug().Str("task", task.name).Msg("background worker cancelled, dropping queued task")
		default:
			return
		}
	}
}

// Drain waits for all in-flight work to complete (up to timeout), THEN cancels
// the context to reject future submissions. This ordering matters:
//
//   - Wait first: in-flight tasks run to completion with a live context
//   - Cancel second: no new tasks accepted after drain returns
//
// The reverse (cancel-then-wait) would abort in-flight tasks that haven't
// started executing yet — the orDone check in the goroutine would see the
// cancelled context and skip the work.
func (w *BackgroundWorker) Drain(timeout time.Duration) {
	// Close ingress BEFORE waiting. Any Submit that has already passed the gate still
	// completes its Add before this returns, because the caller is inside Submit; the gate
	// only has to stop submissions that have not started.
	w.draining.Store(true)
	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		log.Info().Msg("background worker drained cleanly")
	case <-time.After(timeout):
		log.Warn().Msg("background worker drain timed out")
	}
	// Cancel AFTER drain — prevents new submissions but doesn't abort in-flight.
	w.cancel()
}

// Cancel immediately cancels the worker context, causing in-flight tasks to
// receive a cancelled context and new submissions to be dropped. Use this for
// hard shutdown where you don't want to wait for completion.
func (w *BackgroundWorker) Cancel() {
	w.cancel()
}
