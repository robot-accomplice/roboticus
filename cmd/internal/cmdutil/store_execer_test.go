package cmdutil

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// Documents the trap StoreExecer exists to close.
//
// openResolved returns a nil *db.Store on two ordinary paths (no configured database path, or the
// file does not exist). Assigning that nil POINTER to an interface-typed variable yields a NON-nil
// interface, so every downstream `if store != nil` guard passes and the first method call
// dereferences a nil receiver.
//
// This is not hypothetical: core.applyConfigPatchAtPathLocked guards its audit-trail write with
// exactly `if store != nil`, so a command that opened an optional store on a machine with no
// state.db would panic instead of writing config.
func TestRawNilStore_ProducesNonNilInterface_AndPanics(t *testing.T) {
	var store *db.Store //nolint:staticcheck // SA4023: the nil concrete type is the subject under test

	// staticcheck flags the comparison below as "never true" (SA4023). That verdict IS the trap,
	// stated by the analyzer: a nil *db.Store in an interface is never == nil, so every downstream
	// `if store != nil` guard passes and the nil receiver is dereferenced. Asserted, not silenced.
	var raw core.DBExecer = store //nolint:staticcheck // SA4023: the typed-nil is the subject under test
	if raw == nil {               //nolint:staticcheck // SA4023: asserting the comparison is never true
		t.Fatal("expected a typed-nil interface to compare NON-nil; if this now fails, Go's " +
			"interface semantics changed and StoreExecer may be unnecessary")
	}

	defer func() {
		if recover() == nil {
			t.Error("expected ExecContext to panic on a nil *db.Store receiver: if it no longer " +
				"panics, the `store != nil` guards are no longer load-bearing")
		}
	}()
	_, _ = raw.ExecContext(context.Background(), "SELECT 1")
}

// StoreExecer must collapse a nil *db.Store to a TRUE nil interface, so `if store != nil` guards
// correctly skip optional work instead of panicking.
func TestStoreExecer_NilStoreYieldsNilInterface(t *testing.T) {
	if got := StoreExecer(nil); got != nil {
		t.Errorf("StoreExecer(nil) = %v, want a true nil interface", got)
	}
}
