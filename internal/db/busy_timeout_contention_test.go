package db

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"
)

// TestBusyTimeoutEngagesCrossConnection pins the FOUNDATION of the mechanic's
// direct-write contention tolerance: two Store handles on ONE file contend on the
// WAL write lock exactly like two processes (daemon + CLI), and the configured 30s
// busy_timeout makes a blocked writer WAIT for the lock rather than fail
// immediately with SQLITE_BUSY. If a future change dropped busy_timeout to 0, this
// test would fail (the second writer would error instantly instead of waiting),
// so it guards the invariant that a standalone CLI writer can simply wait its turn
// — no daemon dependency. See busy_retry.go for the bounded tail defense layered
// on top for the rare >30s peer hold.
func TestBusyTimeoutEngagesCrossConnection(t *testing.T) {
	path := t.TempDir() + "/busy.db"
	a, err := Open(path)
	if err != nil {
		t.Fatalf("open a: %v", err)
	}
	defer func() { _ = a.Close() }()
	b, err := Open(path)
	if err != nil {
		t.Fatalf("open b: %v", err)
	}
	defer func() { _ = b.Close() }()

	holdFor := 1500 * time.Millisecond
	holding := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = a.InTx(context.Background(), func(tx *sql.Tx) error {
			// Acquire the WAL write lock with a real write, then hold it.
			if _, err := tx.Exec(`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled) VALUES ('busy-a','busy-a','instruction','/x','h',1)`); err != nil {
				return err
			}
			close(holding)
			time.Sleep(holdFor)
			return nil
		})
	}()

	<-holding
	start := time.Now()
	_, execErr := b.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled) VALUES ('busy-b','busy-b','instruction','/y','h',1)`)
	elapsed := time.Since(start)
	wg.Wait()

	if execErr != nil {
		t.Fatalf("busy_timeout must make the blocked writer WAIT, but it failed after %v: %v", elapsed, execErr)
	}
	if elapsed < holdFor/2 {
		t.Fatalf("second writer returned in %v without waiting for the ~%v peer hold; busy_timeout did not engage", elapsed, holdFor)
	}
}
