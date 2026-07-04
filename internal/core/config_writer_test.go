package core

import (
	"context"
	"runtime"
	"sync"
	"testing"
)

// TestRunSerializedConfigWrite_SerializesConcurrentWrites proves the config-writer
// actor runs submitted read-modify-writes one at a time, which is what prevents the
// v1.4.0 lost-update race: several daemon writers (the dashboard OAuth persist, the
// agent set_config tool, background model installs) can now hit the config file
// concurrently, and without serialization one writer's stale reload silently clobbers
// another's write. Every config-write entry point routes its full load->mutate->write
// through RunSerializedConfigWrite, so this asserts the guarantee that makes that safe.
//
// The body does a DELIBERATELY unlocked read-modify-write of a shared counter: it is
// correct ONLY if the actor never overlaps two closures. A lost update leaves
// counter < N (and, un-serialized, the concurrent access also trips -race). The
// runtime.Gosched widens the window a broken implementation would lose an update in.
func TestRunSerializedConfigWrite_SerializesConcurrentWrites(t *testing.T) {
	const writers = 200
	counter := 0
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := RunSerializedConfigWrite(context.Background(), func() error {
				c := counter
				runtime.Gosched()
				counter = c + 1
				return nil
			}); err != nil {
				t.Errorf("serialized write: %v", err)
			}
		}()
	}
	wg.Wait()
	if counter != writers {
		t.Fatalf("counter = %d, want %d — config writes were NOT serialized (lost update)", counter, writers)
	}
}

// TestRunSerializedConfigWrite_ContextCancelBeforeAccept returns the context error
// without running fn when the caller's context is already cancelled — a shutting-down
// caller does not block, and its write does not run half-applied.
func TestRunSerializedConfigWrite_ContextCancelBeforeAccept(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	// Keep the writer busy so the submit cannot be accepted, forcing the ctx path.
	release := make(chan struct{})
	busy := make(chan struct{})
	go func() {
		_ = RunSerializedConfigWrite(context.Background(), func() error {
			close(busy)
			<-release
			return nil
		})
	}()
	<-busy
	err := RunSerializedConfigWrite(ctx, func() error { ran = true; return nil })
	close(release)
	if err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if ran {
		t.Fatal("fn ran despite a cancelled context before acceptance")
	}
}
