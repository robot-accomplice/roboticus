package daemon

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

// A worker that outlives the drain timeout may still query the store. Stop
// must leave the store open for it, or the worker's next query hits a closed
// database (KOP-440).
func TestStop_LeavesStoreOpenWhenAWorkerOutlivesTheDrain(t *testing.T) {
	store := testutil.TempStore(t)
	d := &Daemon{store: store}

	release := make(chan struct{})
	queried := make(chan error, 1)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		<-release
		_, err := store.ExecContext(context.Background(), `SELECT 1`)
		queried <- err
	}()

	drained := d.waitForWorkers(10 * time.Millisecond)
	if drained {
		t.Fatal("waitForWorkers reported a drain while a worker was still held")
	}
	d.closeStoreIfDrained(drained)

	close(release)
	if err := <-queried; err != nil {
		t.Fatalf("the late worker's query failed after shutdown: %v; Stop closed the store under a live goroutine", err)
	}
}

// When every worker finishes, Stop must still close the store.
func TestStop_ClosesStoreWhenWorkersDrain(t *testing.T) {
	store := testutil.TempStore(t)
	d := &Daemon{store: store}

	drained := d.waitForWorkers(time.Second)
	if !drained {
		t.Fatal("waitForWorkers reported a timeout with no worker running")
	}
	d.closeStoreIfDrained(drained)

	if _, err := store.ExecContext(context.Background(), `SELECT 1`); err == nil {
		t.Fatal("store still answers after a clean drain; Stop did not close it")
	}
}
