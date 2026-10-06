package db

import (
	"context"
	"strings"
	"testing"
)

// RECORDED (release soak 2026-08-19). An instance's state.db held ZERO tables while its daemon
// answered /api/health 200 and POST /api/sessions 201, then 500'd 31 consecutive turns. Ping was
// not the missing signal -- a schema-less database pings perfectly, because the connections are
// healthy and there is simply nothing in them. Readiness has to ask the SCHEMA.

func TestReady_MigratedStoreIsReady(t *testing.T) {
	s := testStore(t)
	if err := s.Ready(context.Background()); err != nil {
		t.Fatalf("a migrated store must report ready: %v", err)
	}
}

// The control that gives the test above meaning: prove Ready can FAIL, and that it fails for the
// recorded reason (schema unreadable) rather than a connection fault. Without this, "ready"
// passing proves only that the function returns nil.
func TestReady_FailsWhenTheSchemaIsGone(t *testing.T) {
	s := testStore(t)
	if err := s.Ready(context.Background()); err != nil {
		t.Fatalf("precondition: store should start ready, got %v", err)
	}

	// Drop the table readiness is defined by. The connections stay perfectly alive, which is the
	// whole point: this is the state Ping cannot distinguish from health.
	if _, err := s.writeDB.Exec("DROP TABLE schema_version"); err != nil {
		t.Fatalf("drop schema_version: %v", err)
	}

	if err := s.Ping(); err != nil {
		t.Fatalf("Ping must still SUCCEED here -- that asymmetry is the defect being guarded: %v", err)
	}
	err := s.Ready(context.Background())
	if err == nil {
		t.Fatal("Ready reported a schema-less store as ready; a turn dispatched into it fails at " +
			"the first write, which is how 31 turns failed against a 'healthy' daemon")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "schema") {
		t.Errorf("error %q does not name the schema as the fault, so the operator is sent looking "+
			"at connections instead", err)
	}
}

func TestReady_NilStoreIsNotReady(t *testing.T) {
	var s *Store
	if err := s.Ready(context.Background()); err == nil {
		t.Fatal("a nil store cannot record a turn and must not report ready")
	}
}
