package db

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"roboticus/internal/core"
)

// maxBackgroundWriterYield bounds how long a background writer defers to in-flight
// critical writers at the single serialized writer. The normal wake is immediate
// (the drained channel closes the instant the last critical writer releases); this
// cap is only a backstop so a hung/stuck critical writer can never starve background
// writes indefinitely. 2s is far above any healthy critical hold (sub-millisecond to
// low-millisecond) yet well under the 30s busy_timeout, so it never trips in steady
// state but guarantees forward progress under pathology.
const maxBackgroundWriterYield = 2 * time.Second

// backgroundWriters is the set of WithDBWriter tags that must YIELD the serialized
// writer to startup and the inference path. These are the chatty/maintenance loops
// (diagnostics dominates by VOLUME — many fast writes — which the per-statement
// slow-hold log cannot catch). Everything NOT in this set — the inference path
// (pipeline_persist) and any UNTAGGED caller (startup schema/migrations, plus any
// writer not yet tagged) — is fail-safe critical and never yields, so a forgotten
// tag can never starve a critical path; the worst case is a missed background tag
// keeps the status quo (no yielding), which the per-subsystem accounting surfaces.
var backgroundWriters = map[string]struct{}{
	core.DBWriterDiagnostics:         {},
	core.DBWriterHygiene:             {},
	core.DBWriterAppAutonomy:         {},
	core.DBWriterMemoryConsolidation: {},
	core.DBWriterAgency:              {},
	core.DBWriterTreasury:            {},
	core.DBWriterApprovalReconciler:  {},
	core.DBWriterInferenceCost:       {},
	core.DBWriterHeartbeat:           {},
}

// writerIsCritical reports whether a write must NOT yield (inference path, startup,
// or any untagged/unclassified writer). Only explicitly-tagged background loops yield.
func writerIsCritical(ctx context.Context) bool {
	w := core.DBWriterFromCtx(ctx)
	if w == "" {
		return true
	}
	_, bg := backgroundWriters[w]
	return !bg
}

// writerGate enforces write-admission fairness at the single serialized writer
// (writeDB, SetMaxOpenConns(1)). database/sql already serializes writers, but its
// connection queue is order-of-arrival: a burst of background writes can sit ahead
// of a startup or inference-path write. The gate adds priority on top — background
// writers step out of line while any critical writer is in flight — so no single
// sub-process can monopolize the writer and stall startup/inference (the operator's
// 2026-06-26 directive). It is intentionally NOT a per-caller numeric rate budget:
// fairness here is purely "background yields to critical", which needs no tuning
// data. Numeric per-caller caps are deferred until the per-subsystem accounting
// yields real prod data (Rule 16) — the structure ships now, the tuning rides data.
type writerGate struct {
	mu       sync.Mutex
	critical int           // in-flight critical writers
	drained  chan struct{} // closed when critical falls to 0; replaced for the next cycle
	maxYield time.Duration // bounded background deferral backstop
}

// newWriterGate returns a ready gate with the production yield cap.
func newWriterGate() *writerGate {
	return &writerGate{drained: make(chan struct{}), maxYield: maxBackgroundWriterYield}
}

// acquire admits a write and returns a release func that MUST be called when the
// write (or the whole transaction) completes. Critical writers are counted in
// flight and NEVER block. A background writer yields until in-flight critical
// writers drain, bounded by the yield cap and the caller's own context so it can
// neither deadlock nor be starved. Safe on a nil gate (no-op admission).
func (g *writerGate) acquire(ctx context.Context) func() {
	if g == nil {
		return func() {
			// empty because object is nil
		}
	}
	if writerIsCritical(ctx) {
		g.mu.Lock()
		g.critical++
		g.mu.Unlock()
		return g.releaseCritical
	}

	// Background: yield to in-flight critical writers (bounded). Snapshot the
	// current drained channel while holding the lock; it is closed when the last
	// critical writer releases (the 1->0 transition), which wakes this waiter.
	g.mu.Lock()
	if g.critical == 0 {
		g.mu.Unlock()
		return noopWriterRelease
	}
	ch := g.drained
	g.mu.Unlock()

	timer := time.NewTimer(g.maxYield)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	case <-ctx.Done():
	}
	return noopWriterRelease
}

// releaseCritical decrements the in-flight critical count and, on the 1->0
// transition, wakes every yielding background writer by closing the drained
// channel, then arms a fresh channel for the next cycle.
func (g *writerGate) releaseCritical() {
	g.mu.Lock()
	g.critical--
	if g.critical == 0 {
		close(g.drained)
		g.drained = make(chan struct{})
	}
	g.mu.Unlock()
}

// noopWriterRelease is returned when BeginTx failed: the gate slot was already
// released by finish() on that path, so the caller's deferred release must do
// nothing rather than release a second time.
func noopWriterRelease() {}

// txWriteLabel tags a transaction's lock-hold in the per-subsystem accounting. A
// transaction holds the serialized writer from BEGIN to COMMIT/ROLLBACK — the
// largest holds — so timing it (not just single statements) is what surfaces a
// long-running tx monopolizing the writer. The subsystem identity comes from the
// caller's WithDBWriter tag; this label only marks the row as a transaction.
const txWriteLabel = "(transaction)"

// beginWriteTx starts a transaction on the single serialized writer with the same
// fairness admission and lock-hold accounting as ExecContext, so transactions —
// the biggest holds — cannot bypass the writer-contention safeguard. The returned
// finish func records the whole BEGIN..COMMIT/ROLLBACK hold under the caller's
// WithDBWriter tag and releases the gate; callers MUST defer it. It is the single
// transaction chokepoint shared by InTx and the mechanic-quarantine writer.
func (s *Store) beginWriteTx(ctx context.Context) (*sql.Tx, func(), error) {
	release := s.gate.acquire(ctx)
	start := time.Now()
	tx, err := s.writeDB.BeginTx(ctx, nil)
	// This function must never end the transaction it returns. Ownership transfers
	// to the caller, so a `defer tx.Rollback()` here fires the moment this function
	// returns and kills the transaction before the caller writes anything, every
	// later statement then fails with "transaction has already been committed or
	// rolled back". Static analysis flags the absence of that defer because it
	// cannot see ownership crossing a return boundary; the leak it guards against is
	// handled in InTx, which is where the transaction is actually owned. Likewise
	// finish() only accounts and releases: committing there would re-commit a
	// transaction the caller had deliberately rolled back.
	finish := func() {
		s.recordWriteHold(ctx, time.Since(start), txWriteLabel)
		release()
	}
	if err != nil {
		finish()
		return nil, noopWriterRelease, err
	}
	return tx, finish, nil
}
