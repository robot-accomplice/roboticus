package db

import (
	"context"
	"testing"
)

// The approval reconciler runs resumed turns on the daemon runtime context, so the
// commonest reason a resume fails is that context being cancelled at shutdown. It then
// wrote the dead-letter marker WITH THE SAME CANCELLED CONTEXT, and ExecContext returns
// ctx.Err() before touching the driver -- so the write that makes a strand recoverable
// failed exactly when it was needed.
//
// The row was left with resumed_at SET and resume_error NULL, which is unreachable from
// BOTH halves of the recovery path (ListStrandedResumes and ReopenForResume each filter
// on resume_error IS NOT NULL, and ListApprovedUnresumed skips a claimed row). An
// operator-approved high-risk action was lost with no reply and no recovery short of
// hand-editing SQLite.
//
// This test pins both halves: the cancelled context genuinely cannot write, and the
// detached context the reconciler now uses genuinely can.
func TestDeadLetterWriteNeedsAContextThatOutlivesTheCancellation(t *testing.T) {
	store := testStore(t)
	repo := NewApprovalsRepository(store)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	if err := repo.RecordResumeError(cancelled, "approval-1", "pipeline: context canceled"); err == nil {
		t.Fatal("a cancelled context wrote the dead-letter marker; if this ever becomes true, the bug this guards is gone and so is the reason for WithoutCancel")
	}

	// What the reconciler does now: detach from the cancellation, bound by its own timeout.
	detached := context.WithoutCancel(cancelled)
	if err := repo.RecordResumeError(detached, "approval-1", "pipeline: context canceled"); err != nil {
		t.Fatalf("the detached context could not write the dead-letter marker: %v", err)
	}
}
