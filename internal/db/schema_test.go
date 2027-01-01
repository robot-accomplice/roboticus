package db_test

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

// The interruption record is the forensic output of a cancelled turn. Its columns are asserted
// because a missing one is only discovered when someone needs the record and it is not there.
func TestSchema_TurnInterruptionsCarriesTheForensicColumns(t *testing.T) {
	store := testutil.TempStore(t)
	rows, err := store.QueryContext(context.Background(), `PRAGMA table_info(turn_interruptions)`)
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer func() { _ = rows.Close() }()

	got := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[name] = true
	}
	for _, col := range []string{
		"id", "turn_id", "session_id", "reason", "stage",
		"elapsed_ms", "tools_completed", "tools_in_flight",
		"side_effects_committed", "processes_reaped", "reap_ok",
		"quiesced", "quiesce_ms", "created_at",
	} {
		if !got[col] {
			t.Errorf("turn_interruptions is missing column %q", col)
		}
	}
}
