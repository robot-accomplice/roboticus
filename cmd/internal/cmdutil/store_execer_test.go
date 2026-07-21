package cmdutil

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// Documents the trap StoreExecer exists to close, and how far it is now closed.
//
// The trap itself is Go semantics and is permanent: a nil *db.Store assigned to an interface yields
// a NON-nil interface, so every downstream `if store != nil` guard passes. Optional stores are
// ordinary -- OpenStoreFromConfig/OpenStoreOptional return a nil *Store when no database is
// configured -- so this is reachable from normal code.
//
// What CHANGED: db.Store's methods now guard their nil receiver (db.ErrNilStore), so a typed-nil
// reaching a call site fails NAMED instead of dereferencing. This test previously asserted a panic
// here, and correctly warned that if the panic ever stopped, "the `store != nil` guards are no
// longer load-bearing" -- which is now the case, on purpose.
//
// StoreExecer therefore remains useful but is no longer the only thing preventing a crash: it lets
// an `if store != nil` guard SKIP optional work (the audit-trail write) rather than attempt it and
// take a named error.
func TestRawNilStore_ProducesNonNilInterface_ButFailsNamed(t *testing.T) {
	var store *db.Store //nolint:staticcheck // SA4023: the nil concrete type is the subject under test

	var raw core.DBExecer = store //nolint:staticcheck // SA4023: the typed-nil is the subject under test
	if raw == nil {               //nolint:staticcheck // SA4023: asserting the comparison is never true
		t.Fatal("expected a typed-nil interface to compare NON-nil; if this now fails, Go's " +
			"interface semantics changed and StoreExecer may be unnecessary")
	}

	_, err := raw.ExecContext(context.Background(), "SELECT 1")
	if !errors.Is(err, db.ErrNilStore) {
		t.Errorf("err = %v, want db.ErrNilStore: a nil receiver must fail named rather than "+
			"dereference", err)
	}
}

// StoreExecer must collapse a nil *db.Store to a TRUE nil interface, so `if store != nil` guards
// correctly skip optional work instead of panicking.
func TestStoreExecer_NilStoreYieldsNilInterface(t *testing.T) {
	if got := StoreExecer(nil); got != nil {
		t.Errorf("StoreExecer(nil) = %v, want a true nil interface", got)
	}
}
