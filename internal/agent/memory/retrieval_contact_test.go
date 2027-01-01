package memory

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

func TestRetriever_MarkContacted_AsyncDoesNotBlockReadPathAndPersists(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	old := "2020-01-01 00:00:00"
	_, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state, created_at, last_contacted_at)
		 VALUES ('ep-async', 'fact', 'test contact bump', 5, 'active', ?, ?)`, old, old)
	if err != nil {
		t.Fatalf("seed episodic_memory: %v", err)
	}

	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)

	// Hold the single SQLite write lock inside InTx while markContacted runs on the read path.
	locked := make(chan struct{})
	release := make(chan struct{})
	txDone := make(chan error, 1)
	go func() {
		txDone <- store.InTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
				 VALUES ('ep-lock', 'fact', 'holding writer lock', 5, 'active')`); err != nil {
				close(locked)
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	start := time.Now()
	mr.markContacted(ctx, []Evidence{{SourceTable: "episodic_memory", SourceID: "ep-async"}})
	elapsed := time.Since(start)
	close(release)
	if err := <-txDone; err != nil {
		t.Fatalf("writer tx: %v", err)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("markContacted blocked for %v while SQLite writer was held; must be non-blocking", elapsed)
	}

	mr.WaitContacted()

	var updated string
	if err := store.QueryRowContext(ctx, `SELECT last_contacted_at FROM episodic_memory WHERE id = 'ep-async'`).Scan(&updated); err != nil {
		t.Fatalf("read last_contacted_at: %v", err)
	}
	if updated == old {
		t.Fatalf("expected last_contacted_at to be updated asynchronously, still %q", updated)
	}
}
