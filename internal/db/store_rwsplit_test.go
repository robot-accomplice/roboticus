package db

import (
	"context"
	"sync"
	"testing"
)

// A file-backed store must use a dedicated single-connection writer pool (so
// writes serialize and never starve each other into SQLITE_BUSY / widen the
// corruption window) alongside a multi-connection read pool (WAL concurrent
// readers). RCA 2026-06-11 + prior production corruption (state.db.corrupt.*).
func TestStore_FileBackedUsesDedicatedWriterAndReadPool(t *testing.T) {
	store := openTestStore(t) // file-based temp DB
	if store.writeDB == store.readDB {
		t.Fatal("file-backed store must use separate write and read pools")
	}
	if got := store.writeDB.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("writer pool MaxOpenConnections = %d, want 1 (serialized writer)", got)
	}
	if got := store.readDB.Stats().MaxOpenConnections; got <= 1 {
		t.Fatalf("read pool MaxOpenConnections = %d, want > 1 (concurrent readers)", got)
	}
}

// Two pools to a :memory: DSN would be two SEPARATE databases (each :memory:
// connection is isolated), so in-memory must share one handle.
func TestStore_InMemorySharesSingleHandle(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if store.writeDB != store.readDB {
		t.Fatal("in-memory store must share one handle; two pools to :memory: are separate databases")
	}
}

// A committed write on the writer pool must be visible to a subsequent read on
// the read pool (WAL: a fresh read transaction sees the latest commit).
func TestStore_ReadYourWritesAcrossPools(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `CREATE TABLE rwsplit_ryow (n INTEGER)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO rwsplit_ryow (n) VALUES (424242)`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	var n int
	if err := store.QueryRowContext(ctx, `SELECT n FROM rwsplit_ryow`).Scan(&n); err != nil {
		t.Fatalf("read via read pool: %v", err)
	}
	if n != 424242 {
		t.Fatalf("read-your-writes across pools failed: got %d", n)
	}
}

// Concurrent writers must serialize cleanly through the single writer pool —
// every write lands, none errors with SQLITE_BUSY.
func TestStore_ConcurrentWritersSerializeWithoutError(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `CREATE TABLE rwsplit_probe (n INTEGER)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	const writers = 16
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := store.ExecContext(ctx, `INSERT INTO rwsplit_probe (n) VALUES (?)`, i); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent write errored (the serialized writer should prevent SQLITE_BUSY): %v", err)
	}
	var count int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM rwsplit_probe`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != writers {
		t.Fatalf("count = %d, want %d", count, writers)
	}
}
