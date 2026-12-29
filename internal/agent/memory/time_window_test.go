package memory

import (
	"testing"
	"time"
)

// WHY. A question about a time must point at that time, measured from the moment it is asked,
// and a question with no time word must get no window (it keeps "newer is better").
func TestParseTimeWindow(t *testing.T) {
	// Wednesday 9 December 2026, 13:00.
	now := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		q              string
		newest, oldest float64 // record ages in days
	}{
		{"which hike did we do on Monday", 1 + 13.0/24, 2 + 13.0/24},
		{"what did I eat at dinner on Tuesday", 13.0 / 24, 1 + 13.0/24},
		{"what did Ashley order last night", 13.0/24 - 0.25, 13.0/24 + 0.25},
		{"what were we thinking of doing this morning", 0, 13.0 / 24},
		{"what was wrong with the printer yesterday", 13.0 / 24, 1 + 13.0/24},
		{"what happened to the printer last month", 8 + 13.0/24, 38 + 13.0/24},
		{"what did I say three days ago", 2 + 13.0/24, 3 + 13.0/24},
	} {
		w, ok := ParseTimeWindow(tc.q, now)
		if !ok || abs(w.NewestAgeDays-tc.newest) > 1e-9 || abs(w.OldestAgeDays-tc.oldest) > 1e-9 {
			t.Errorf("%q: want ages [%.3f, %.3f], got %+v ok=%v", tc.q, tc.newest, tc.oldest, w, ok)
		}
	}
	for _, q := range []string{"what time is our return flight", "where do we live", "which hotel are we staying at"} {
		if w, ok := ParseTimeWindow(q, now); ok {
			t.Errorf("%q: want no window, got %+v", q, w)
		}
	}
}

// WHY. The time match is a sliding score (principal, 2026-12-09): full inside the window, lower
// with distance, never zero, so a strong match from another time still reaches the band.
func TestTimeWindow_TimeMatchSlides(t *testing.T) {
	w := TimeWindow{NewestAgeDays: 1, OldestAgeDays: 2}
	if w.TimeMatch(1.5) != 1 {
		t.Fatal("inside the window the match must be 1")
	}
	near, far := w.TimeMatch(3), w.TimeMatch(30)
	if !(near < 1 && far < near && far > timeMatchFloor) || w.TimeMatch(0.5) >= 1 {
		t.Fatalf("want a falling match outside the window, above the floor: near %v far %v", near, far)
	}
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// WHY. For a question about last month, the old record is the answer: the window must outrank
// freshness in fusion, or the newest record always wins.
func TestFuseIn_WindowReplacesFreshness(t *testing.T) {
	cands := []Evidence{
		{Content: "printer jams on A3", SourceTier: TierSemantic, Score: 0.5, FTSScore: 1, AgeDays: 1},
		{Content: "printer replaced with a Ricoh", SourceTier: TierSemantic, Score: 0.5, FTSScore: 1, AgeDays: 30},
	}
	w := TimeWindow{NewestAgeDays: 8.5, OldestAgeDays: 38.5}
	scoreOf := func(fused []Evidence, age float64) float64 {
		for _, ev := range fused {
			if ev.AgeDays == age {
				return ev.FusionScore
			}
		}
		return -1
	}
	fused, _ := NewFuser(DefaultFusionConfig()).FuseIn(cands, &w)
	if scoreOf(fused, 30) <= scoreOf(fused, 1) {
		t.Fatalf("want the record inside last month above yesterday's: %v vs %v", scoreOf(fused, 30), scoreOf(fused, 1))
	}
	plain, _ := NewFuser(DefaultFusionConfig()).FuseIn(cands, nil)
	if scoreOf(plain, 1) <= scoreOf(plain, 30) {
		t.Fatal("without a window, the newer record must still win")
	}
}
