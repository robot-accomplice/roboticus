package sessionlock

import "testing"

// One entry per session that ever ran a turn would grow without bound in a long-lived daemon. The
// entry must go when the last turn of the session releases it.
func TestLocks_EntryGoesWhenTheLastHolderReleases(t *testing.T) {
	var l Locks
	release := l.Acquire("s1")
	if len(l.m) != 1 {
		t.Fatalf("entries = %d while held, want 1", len(l.m))
	}
	release()
	if len(l.m) != 0 {
		t.Fatalf("entries = %d after release, want 0", len(l.m))
	}
}
