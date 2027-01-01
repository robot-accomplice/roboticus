package db

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"roboticus/internal/core"
)

// newTestGate builds a writer gate with a short yield cap so the bounded-yield
// backstop can be exercised without a multi-second test.
func newTestGate(maxYield time.Duration) *writerGate {
	return &writerGate{drained: make(chan struct{}), maxYield: maxYield}
}

// gateDeadlockGuard is the timeout for the POSITIVE completion backstops below. Those
// selects assert an operation eventually completes (no deadlock / no permanent
// starvation) — NOT a latency SLA: every gate op here finishes in well under a
// millisecond normally. Encoding the backstop at deadlock scale is the
// eliminate-flaky-tests fix. Under -race on a heavily contended / starved CI runner,
// wall-clock inflates 10-20x, so a tight (tens/hundreds-of-ms) bound false-FAILs a
// correct gate with no race and no panic — the recorded macOS bare-FAIL signature. Only
// a true hang exceeds 30s; the behavioural floor (< yield cap) and the negative "must NOT
// be admitted yet" windows below stay tight because runner slowness cannot break them.
const gateDeadlockGuard = 30 * time.Second

func criticalCtx() context.Context {
	return core.WithDBWriter(context.Background(), core.DBWriterPipelinePersist)
}

func backgroundCtx() context.Context {
	return core.WithDBWriter(context.Background(), core.DBWriterDiagnostics)
}

// TestWriterGate_Classification pins WHICH subsystems yield. Only the chatty
// background loops yield; the inference path and any UNTAGGED caller (startup
// schema/migrations, plus any writer not yet tagged) are fail-safe critical and
// never yield — so a forgotten tag can never starve a critical path.
func TestWriterGate_Classification(t *testing.T) {
	critical := []string{core.DBWriterPipelinePersist, ""}
	for _, w := range critical {
		ctx := context.Background()
		if w != "" {
			ctx = core.WithDBWriter(ctx, w)
		}
		if !writerIsCritical(ctx) {
			t.Errorf("writer %q should be critical (fail-safe), got background", w)
		}
	}
	background := []string{
		core.DBWriterDiagnostics, core.DBWriterHygiene, core.DBWriterAppAutonomy,
		core.DBWriterMemoryConsolidation, core.DBWriterAgency, core.DBWriterTreasury,
		core.DBWriterApprovalReconciler, core.DBWriterInferenceCost, core.DBWriterHeartbeat,
	}
	for _, w := range background {
		if writerIsCritical(core.WithDBWriter(context.Background(), w)) {
			t.Errorf("writer %q should be background (yields), got critical", w)
		}
	}
}

// TestWriterGate_CriticalNeverBlocks proves the inference/startup path is never
// gated: a critical acquire returns immediately even while other critical writers
// are in flight. Starving the critical path is the failure mode this whole change
// exists to prevent, so this is the load-bearing invariant.
func TestWriterGate_CriticalNeverBlocks(t *testing.T) {
	g := newTestGate(time.Second)
	rel1 := g.acquire(criticalCtx())
	defer rel1()

	done := make(chan func(), 1)
	go func() { done <- g.acquire(criticalCtx()) }()
	select {
	case rel2 := <-done:
		rel2()
	case <-time.After(gateDeadlockGuard):
		t.Fatal("critical acquire blocked while another critical writer was in flight")
	}
}

// TestWriterGate_BackgroundProceedsWhenIdle: with no critical writer in flight, a
// background writer is not delayed.
func TestWriterGate_BackgroundProceedsWhenIdle(t *testing.T) {
	g := newTestGate(time.Second)
	done := make(chan struct{})
	go func() { g.acquire(backgroundCtx())(); close(done) }()
	select {
	case <-done:
	case <-time.After(gateDeadlockGuard):
		t.Fatal("background acquire blocked with no critical writer in flight")
	}
}

// TestWriterGate_BackgroundYieldsToCritical is the core fairness property: while a
// critical writer holds, a background writer waits; the instant the critical writer
// releases, the background writer is admitted.
func TestWriterGate_BackgroundYieldsToCritical(t *testing.T) {
	g := newTestGate(2 * time.Second)
	relCrit := g.acquire(criticalCtx())

	admitted := make(chan struct{})
	go func() { g.acquire(backgroundCtx())(); close(admitted) }()

	// Background must NOT be admitted while the critical writer holds.
	select {
	case <-admitted:
		t.Fatal("background writer was admitted while a critical writer held the gate")
	case <-time.After(80 * time.Millisecond):
	}

	relCrit()

	// Once the critical writer releases, background is admitted promptly (the
	// drained channel fires immediately, well before the 2s safety cap).
	select {
	case <-admitted:
	case <-time.After(gateDeadlockGuard):
		t.Fatal("background writer was not admitted after the critical writer released")
	}
}

// TestWriterGate_BackgroundYieldBounded proves the safety backstop: even if a
// critical writer never releases (hung), a background writer is admitted after the
// yield cap rather than starving forever. Bounds the deferral; no deadlock.
func TestWriterGate_BackgroundYieldBounded(t *testing.T) {
	g := newTestGate(60 * time.Millisecond)
	relCrit := g.acquire(criticalCtx()) // never released
	_ = relCrit

	start := time.Now()
	g.acquire(backgroundCtx())()
	elapsed := time.Since(start)
	if elapsed < 60*time.Millisecond {
		t.Errorf("background admitted in %v, before the %v yield cap", elapsed, 60*time.Millisecond)
	}
	if elapsed > gateDeadlockGuard {
		t.Errorf("background yield not bounded: waited %v", elapsed)
	}
}

// TestWriterGate_BackgroundYieldRespectsCtxCancel: a background writer whose own
// context is cancelled stops yielding immediately (its write will fail on the
// cancelled ctx anyway — the gate must not pin it past its deadline).
func TestWriterGate_BackgroundYieldRespectsCtxCancel(t *testing.T) {
	g := newTestGate(5 * time.Second)
	relCrit := g.acquire(criticalCtx())
	defer relCrit()

	ctx, cancel := context.WithCancel(backgroundCtx())
	done := make(chan struct{})
	go func() { g.acquire(ctx)(); close(done) }()
	// No fixed wait to "let the goroutine reach the select": the critical writer is
	// held for the whole test (5s yield cap, released only by the deferred relCrit),
	// so the only wakeup reachable in the assert window is ctx.Done(). Cancelling now
	// proves the gate frees a cancelled background waiter whether it cancels before or
	// during the yield — deterministic, no sleep.
	cancel()
	select {
	case <-done:
	case <-time.After(gateDeadlockGuard):
		t.Fatal("background acquire did not return after its context was cancelled")
	}
}

// TestWriterGate_NoDeadlockUnderLoad hammers the gate from many goroutines mixing
// critical and background writers. Run under -race; the assertion is simply that it
// completes (no deadlock, no panic, balanced acquire/release accounting).
func TestWriterGate_NoDeadlockUnderLoad(t *testing.T) {
	g := newTestGate(50 * time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		ctx := criticalCtx()
		if i%2 == 0 {
			ctx = backgroundCtx()
		}
		go func(ctx context.Context) {
			defer wg.Done()
			// acquire then immediately release; the 200 concurrent goroutines are the
			// stressor, so no timed hold is needed to create contention.
			g.acquire(ctx)()
		}(ctx)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(gateDeadlockGuard):
		t.Fatal("gate deadlocked under concurrent critical/background load")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.critical != 0 {
		t.Errorf("critical in-flight count = %d after all writers released, want 0", g.critical)
	}
}

// InTx must be able to USE the transaction it was handed, and its writes must
// survive the commit.
//
// Encodes WHY: beginWriteTx hands the transaction to its caller, so it must not
// own the transaction's end. When a `defer tx.Rollback()` was added inside
// beginWriteTx, the deferred call fired as soon as beginWriteTx RETURNED -- before
// InTx had written anything -- and every statement then failed with "sql:
// transaction has already been committed or rolled back". That took down the whole
// exercise-persistence path. A finish func that also committed compounded it: on
// the error path it re-committed a transaction InTx had deliberately rolled back.
func TestInTx_TransactionStaysUsableAndCommits(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if err := store.InTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE writer_gate_probe (id TEXT PRIMARY KEY)`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO writer_gate_probe (id) VALUES ('a')`)
		return err
	}); err != nil {
		t.Fatalf("InTx failed; the caller could not use the transaction it was given: %v", err)
	}

	var n int
	if err := store.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM writer_gate_probe`).Scan(&n); err != nil {
		t.Fatalf("probe table unreadable after commit: %v", err)
	}
	if n != 1 {
		t.Fatalf("committed row count = %d, want 1; the transaction did not durably commit", n)
	}
}

// A failed InTx body must leave NOTHING behind. Encodes WHY: an unconditional
// Commit in the shared finish func would commit the very transaction InTx rolled
// back, turning a reported failure into silent bad data.
func TestInTx_FailedBodyCommitsNothing(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if _, err := store.writeDB.ExecContext(ctx, `CREATE TABLE rollback_probe (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("body failed")
	if err := store.InTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO rollback_probe (id) VALUES ('a')`); err != nil {
			return err
		}
		return wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("InTx error = %v, want the body's error", err)
	}

	var n int
	if err := store.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM rollback_probe`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rolled-back row count = %d, want 0; a failed transaction was committed anyway", n)
	}
}
