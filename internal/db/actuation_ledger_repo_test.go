package db

import (
	"context"
	"errors"
	"testing"
)

const (
	jobA = "https://www.example-target.test/en/listings/detail/92eb6c9a-ab65-4c65-bbd5-f155b1113479"
	jobB = "https://www.example-target.test/en/listings/detail/46954795-941e-4eda-bfa8-c139175d78c8"
)

// Silence is not a success claim.
//
// The ledger's whole purpose is to hold a FACT where the framework previously held none: a model
// asserting "Submit Success: Yes" after three observed failures contradicted nothing. So an action
// nobody recorded must read UNVERIFIED, never success -- absence of evidence recorded as absence.
func TestActuationOutcome_UnrecordedReadsUnverified(t *testing.T) {
	store := testTempStore(t)
	got, _, err := ActuationOutcome(context.Background(), store, "s1", jobA, ActuationFormSubmit)
	if !errors.Is(err, ErrNoActuation) {
		t.Fatalf("err = %v, want ErrNoActuation", err)
	}
	if got != ActuationUnverified {
		t.Errorf("terminal = %q, want %q: an unrecorded action must never read as success", got, ActuationUnverified)
	}
}

// The real incident: the submit FAILED and the model claimed success. The ledger must hold the
// failure so the claim is contradictable.
func TestActuationOutcome_RecordsTheFailureTheModelDenied(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	const detail = "Browser action failed: cdp: Node is not a file input element"

	if err := RecordActuation(ctx, store, "s1", jobB, ActuationFileAttach, ActuationFailed, detail); err != nil {
		t.Fatal(err)
	}
	got, gotDetail, err := ActuationOutcome(ctx, store, "s1", jobB, ActuationFileAttach)
	if err != nil {
		t.Fatal(err)
	}
	if got != ActuationFailed {
		t.Errorf("terminal = %q, want %q", got, ActuationFailed)
	}
	if gotDetail != detail {
		t.Errorf("detail = %q, want the tool's VERBATIM failure text (the RCA trail must not carry a summary)", gotDetail)
	}
}

// An honest retry must resolve to the terminal outcome, not fragment into rows and not leave the
// earlier failure standing. Web actuation retries constantly -- a stale ref forces a re-read -- and a
// guard that fired on a recovered failure would be wrong on the normal path.
func TestRecordActuation_HonestRetryResolvesToTerminalSuccess(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	if err := RecordActuation(ctx, store, "s1", jobB, ActuationFormSubmit, ActuationFailed, "stale ref"); err != nil {
		t.Fatal(err)
	}
	// Same page, re-read, new ref: the retry lands on the SAME ledger row.
	if err := RecordActuation(ctx, store, "s1", jobB, ActuationFormSubmit, ActuationSuccess, ""); err != nil {
		t.Fatal(err)
	}

	got, _, err := ActuationOutcome(ctx, store, "s1", jobB, ActuationFormSubmit)
	if err != nil {
		t.Fatal(err)
	}
	if got != ActuationSuccess {
		t.Errorf("terminal = %q, want %q: an honest recovery must not leave a failure standing", got, ActuationSuccess)
	}

	rows, err := SessionActuations(ctx, store, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1: attempts update IN PLACE (state.db is contended; never a row per attempt)", len(rows))
	}
	if rows[0].Attempts != 2 {
		t.Errorf("attempts = %d, want 2: the retry must be visible without fragmenting the record", rows[0].Attempts)
	}
}

// The fatal case that killed keying on the action CLASS: one session applies to job A, then job B.
// A genuine success for A must NOT clear an unverified/failed claim about B. This is the functional-gate loop,
// not an edge case, and it fails OPEN -- a fabricated "I applied to B" would be cleared by A.
func TestActuationOutcome_SuccessForJobADoesNotClearJobB(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	if err := RecordActuation(ctx, store, "s1", jobA, ActuationFormSubmit, ActuationSuccess, ""); err != nil {
		t.Fatal(err)
	}
	if err := RecordActuation(ctx, store, "s1", jobB, ActuationFormSubmit, ActuationFailed, "no confirmation received"); err != nil {
		t.Fatal(err)
	}

	if got, _, err := ActuationOutcome(ctx, store, "s1", jobA, ActuationFormSubmit); err != nil || got != ActuationSuccess {
		t.Errorf("job A terminal = %q (err %v), want success", got, err)
	}
	got, _, err := ActuationOutcome(ctx, store, "s1", jobB, ActuationFormSubmit)
	if err != nil {
		t.Fatal(err)
	}
	if got == ActuationSuccess {
		t.Fatal("job B reads SUCCESS because job A succeeded: a genuine application would clear a " +
			"fabricated one in the same session, and the record is transmitted to the the authority")
	}
	if got != ActuationFailed {
		t.Errorf("job B terminal = %q, want %q", got, ActuationFailed)
	}
}

// Sessions must not bleed into each other for the same page.
func TestActuationOutcome_IsScopedToItsSession(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	if err := RecordActuation(ctx, store, "s1", jobB, ActuationFormSubmit, ActuationSuccess, ""); err != nil {
		t.Fatal(err)
	}
	got, _, err := ActuationOutcome(ctx, store, "s2", jobB, ActuationFormSubmit)
	if !errors.Is(err, ErrNoActuation) || got == ActuationSuccess {
		t.Errorf("session s2 saw s1's actuation (terminal=%q, err=%v)", got, err)
	}
}

// A nil store must fail named rather than dereference (the typed-nil class).
func TestActuationLedger_NilStoreFailsNamed(t *testing.T) {
	if err := RecordActuation(context.Background(), nil, "s1", jobA, ActuationFormSubmit, ActuationSuccess, ""); !errors.Is(err, ErrNilStore) {
		t.Errorf("RecordActuation err = %v, want ErrNilStore", err)
	}
	if _, _, err := ActuationOutcome(context.Background(), nil, "s1", jobA, ActuationFormSubmit); !errors.Is(err, ErrNilStore) {
		t.Errorf("ActuationOutcome err = %v, want ErrNilStore", err)
	}
}
