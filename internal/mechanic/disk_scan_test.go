package mechanic

import (
	"testing"
	"time"
)

// TestPlanRetention_KeepsNewestDeletesOlder pins the CORE safety contract of the
// disk domain: given a homogeneous population, retention keeps the newest `keep`
// entries and marks EVERY older one for removal. This is the single primitive
// every reclaim class routes through, so its correctness is load-bearing for
// "never delete inside the recovery window we promised to keep".
func TestPlanRetention_KeepsNewestDeletesOlder(t *testing.T) {
	base := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	entries := []reclaimEntry{
		{Path: "a", ModTime: base.Add(-4 * time.Hour)},
		{Path: "b", ModTime: base.Add(-1 * time.Hour)}, // newest
		{Path: "c", ModTime: base.Add(-3 * time.Hour)},
		{Path: "d", ModTime: base.Add(-2 * time.Hour)},
	}
	remove := planRetention(entries, 2)
	// Keep newest 2 = b (-1h), d (-2h); remove c (-3h), a (-4h).
	got := map[string]bool{}
	for _, e := range remove {
		got[e.Path] = true
	}
	if len(remove) != 2 || !got["c"] || !got["a"] {
		t.Fatalf("planRetention(keep=2) should remove the 2 OLDEST (a,c); got %+v", remove)
	}
	if got["b"] || got["d"] {
		t.Fatal("planRetention must never remove an entry inside the newest-keep window")
	}
}

// TestPlanRetention_CountAtOrBelowKeepRemovesNothing: when the population already
// fits within the retention window, nothing is reclaimed. A retention pass on a
// small backup set must be a no-op, not a delete.
func TestPlanRetention_CountAtOrBelowKeepRemovesNothing(t *testing.T) {
	entries := []reclaimEntry{
		{Path: "a", ModTime: time.Unix(1, 0)},
		{Path: "b", ModTime: time.Unix(2, 0)},
	}
	if remove := planRetention(entries, 2); len(remove) != 0 {
		t.Fatalf("keep>=count must remove nothing; got %+v", remove)
	}
	if remove := planRetention(entries, 5); len(remove) != 0 {
		t.Fatalf("keep>count must remove nothing; got %+v", remove)
	}
}

// TestPlanRetention_NonPositiveKeepIsFailSafe: a resolved keep of 0 or negative is
// a caller bug; retention must FAIL SAFE (remove nothing) rather than wipe the
// whole population. This guards against a misconfigured/zero knob ever mass-
// deleting the operator's backups.
func TestPlanRetention_NonPositiveKeepIsFailSafe(t *testing.T) {
	entries := []reclaimEntry{
		{Path: "a", ModTime: time.Unix(1, 0)},
		{Path: "b", ModTime: time.Unix(2, 0)},
		{Path: "c", ModTime: time.Unix(3, 0)},
	}
	if remove := planRetention(entries, 0); len(remove) != 0 {
		t.Fatalf("keep=0 must be fail-safe (remove nothing); got %+v", remove)
	}
	if remove := planRetention(entries, -1); len(remove) != 0 {
		t.Fatalf("keep<0 must be fail-safe (remove nothing); got %+v", remove)
	}
}

// TestPlanRetention_DeterministicTieBreak: entries with identical mtimes (e.g. a
// db+wal+shm forensic set written in the same second) must order deterministically
// so a repair proposal is stable across runs and tests are not flaky.
func TestPlanRetention_DeterministicTieBreak(t *testing.T) {
	ts := time.Unix(100, 0)
	entries := []reclaimEntry{
		{Path: "z", ModTime: ts},
		{Path: "a", ModTime: ts},
		{Path: "m", ModTime: ts},
	}
	r1 := planRetention(entries, 1)
	r2 := planRetention(entries, 1)
	if len(r1) != 2 || len(r2) != 2 {
		t.Fatalf("keep=1 of 3 tied should remove 2; got %d and %d", len(r1), len(r2))
	}
	if r1[0].Path != r2[0].Path || r1[1].Path != r2[1].Path {
		t.Fatalf("tie-break must be deterministic across runs; got %+v vs %+v", r1, r2)
	}
}
