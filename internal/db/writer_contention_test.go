package db

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

// TestWriterContention_AccountsPerSubsystem pins the Rule-14 per-subsystem write
// accounting at the single serialized writer: each core.WithDBWriter tag accrues its
// own write count, and untagged writes accrue under "untagged" rather than being
// lost. This is the recorded state the DB-access fairness safeguard reasons about —
// which subsystem monopolizes the writer the rest of the system queues behind.
func TestWriterContention_AccountsPerSubsystem(t *testing.T) {
	store := openTestStore(t)
	hctx := core.WithDBWriter(context.Background(), "hygiene")
	dctx := core.WithDBWriter(context.Background(), "diagnostics")

	for i := 0; i < 3; i++ {
		if _, err := store.ExecContext(hctx, `CREATE TABLE IF NOT EXISTS wc_h (id INTEGER)`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ExecContext(dctx, `CREATE TABLE IF NOT EXISTS wc_d (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	// An untagged write accrues under "untagged", not lost.
	if _, err := store.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS wc_u (id INTEGER)`); err != nil {
		t.Fatal(err)
	}

	got := map[string]int64{}
	for _, s := range store.WriterContention() {
		got[s.Writer] = s.Count
	}
	if got["hygiene"] != 3 {
		t.Errorf("hygiene write count = %d, want 3", got["hygiene"])
	}
	if got["diagnostics"] != 1 {
		t.Errorf("diagnostics write count = %d, want 1", got["diagnostics"])
	}
	if got["untagged"] < 1 {
		t.Errorf("untagged write count = %d, want >=1 (schema init + the untagged probe)", got["untagged"])
	}
}
