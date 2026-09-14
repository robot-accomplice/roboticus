package db

import (
	"context"
	"errors"
	"testing"
)

// A nil *Store reaching a method must fail with a NAMED error, not a nil dereference.
//
// Go's typed-nil trap makes this reachable from ordinary code, not just from a mistake: a nil
// *Store assigned to an interface (core.DBExecer, db.Querier) yields a NON-nil interface, so every
// `if store != nil` guard downstream passes and the first call dereferences the nil receiver. And
// optional stores are normal -- OpenStoreFromConfig/OpenStoreOptional return (nil, noop, nil) when
// no database is configured, which is exactly what a machine with no state.db has.
//
// Guarding at the receiver kills the class at its source, so the collapse helpers
// (db.QuerierOrNil, cmdutil.StoreExecer) become a convenience rather than the only thing standing
// between an optional store and a panic.
func TestNilStore_MethodsFailNamedInsteadOfPanicking(t *testing.T) {
	var s *Store // nil, as openResolved returns for an absent database
	ctx := context.Background()

	t.Run("ExecContext", func(t *testing.T) {
		_, err := s.ExecContext(ctx, "SELECT 1")
		if !errors.Is(err, ErrNilStore) {
			t.Errorf("err = %v, want ErrNilStore", err)
		}
	})

	t.Run("QueryContext", func(t *testing.T) {
		_, err := s.QueryContext(ctx, "SELECT 1")
		if !errors.Is(err, ErrNilStore) {
			t.Errorf("err = %v, want ErrNilStore", err)
		}
	})
}

// ExecContext is the whole core.DBExecer surface, so this is the case that matters most: a nil
// *Store handed to a DBExecer parameter now returns an error instead of dereferencing, even when
// the caller forgot to collapse it to a true nil interface.
func TestNilStore_TypedNilThroughAnInterface_NoLongerPanics(t *testing.T) {
	var s *Store //nolint:staticcheck // SA4023: the nil concrete type is the subject under test

	// The trap: assigning the nil POINTER to an interface yields a NON-nil interface.
	var q Querier = s //nolint:staticcheck // SA4023: the typed-nil is the subject under test
	if q == nil {     //nolint:staticcheck // SA4023: asserting the comparison is never true
		t.Fatal("expected a typed-nil interface to compare NON-nil; if this changed, the collapse " +
			"helpers may be unnecessary")
	}

	// Before the receiver guard, this dereferenced s.gate and panicked.
	if _, err := q.ExecContext(context.Background(), "SELECT 1"); !errors.Is(err, ErrNilStore) {
		t.Errorf("err = %v, want ErrNilStore: a guard that passed a typed-nil must now get an error, "+
			"not a panic", err)
	}
}
