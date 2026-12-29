package core

import (
	"fmt"
	"sync"
	"testing"
)

func TestConfigHolder_ConcurrentSnapshotsAreIsolatedAndRaceFree(t *testing.T) {
	initial := DefaultConfig()
	initial.Agent.Name = "boot"
	holder := NewConfigHolder(&initial)

	bootSnap := holder.Current()
	if bootSnap == nil || bootSnap.Agent.Name != "boot" {
		t.Fatalf("initial snapshot = %#v, want Agent.Name=boot", bootSnap)
	}

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				next := DefaultConfig()
				next.Agent.Name = fmt.Sprintf("agent-%d-%d", id, i)
				next.Agency.Enabled = i%2 == 0
				next.Security.AllowedPaths = []string{fmt.Sprintf("/tmp/path-%d-%d", id, i)}
				holder.Store(&next)
			}
		}(w)
	}

	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				snap := holder.Current()
				if snap == nil {
					t.Errorf("Current() returned nil during concurrent Store")
					return
				}
				_ = snap.Agent.Name
				_ = snap.Agency.Enabled
				_ = len(snap.Security.AllowedPaths)
			}
		}()
	}

	wg.Wait()

	// Previously acquired snapshot must remain unmodified by subsequent Store calls.
	if bootSnap.Agent.Name != "boot" {
		t.Fatalf("boot snapshot mutated in place: got %q, want %q", bootSnap.Agent.Name, "boot")
	}
}
