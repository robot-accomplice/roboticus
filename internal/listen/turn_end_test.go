package listen

import (
	"context"
	"testing"
)

func TestHeuristicTurnEndEvaluator(t *testing.T) {
	eval := HeuristicTurnEndEvaluator{}
	cases := []struct {
		text     string
		complete bool
	}{
		{"Turn on the lights.", true},
		{"What time is it?", true},
		{"Check my calendar and", false},
		{"I was thinking about", false},
		{"Wait, um", false},
		{"First item,", false},
		{"Looks good", true},
	}
	for _, tc := range cases {
		dec := eval.EvaluateTurnEnd(context.Background(), tc.text)
		if dec.Complete != tc.complete {
			t.Errorf("EvaluateTurnEnd(%q) = %+v, want complete=%v", tc.text, dec, tc.complete)
		}
	}
}

func TestSegmenter_AdaptiveHangoverExtendsOnIncompleteClause(t *testing.T) {
	cfg := VADConfig{
		EnergyFloor:                 100,
		MinZeroCrossings:            2,
		HangoverFrames:              2,
		AdaptiveTurnEnd:             true,
		MidClauseHangoverMultiplier: 2.0,
	}
	seg := NewSegmenter(cfg)
	voiced := []int16{500, -500, 500, -500, 500, -500}
	silent := []int16{0, 0, 0, 0, 0, 0}

	// Start speech.
	if _, done := seg.PushWithTurnEnd(voiced, true); done {
		t.Fatal("voiced frame should not close segment")
	}
	// 3 silent frames would close at HangoverFrames=2, but incomplete=true extends to 4.
	for i := 0; i < 4; i++ {
		if _, done := seg.PushWithTurnEnd(silent, true); done {
			t.Fatalf("frame %d closed early despite adaptive mid-clause hangover=4", i+1)
		}
	}
	// 5th silent frame exceeds extended hangover=4 and closes.
	if out, done := seg.PushWithTurnEnd(silent, true); !done || len(out) == 0 {
		t.Fatalf("expected segment close after exceeding extended hangover")
	}
}
