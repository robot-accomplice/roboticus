package memory

import "testing"

// secondsInDays converts seconds to the fractional days that AgeDays holds (julianday difference).
func secondsInDays(s float64) float64 { return s / 86400 }

// WHY. Record age is part of pertinence, and the principal set the rule on 2026-12-09: freshness is
// a sliding score over elapsed time, not a flat value under a threshold. The old factor was 1.0 for
// every record under 30 days, so two records a month apart scored the same.
func TestFusionFreshness_FallsWithEveryElapsedSecond(t *testing.T) {
	cfg := DefaultFusionConfig()
	prev := fusionFreshnessFactor(Evidence{AgeDays: 0}, cfg)
	if prev != 1 {
		t.Fatalf("a record of age 0 must have factor 1, got %v", prev)
	}
	for _, age := range []float64{secondsInDays(1), secondsInDays(60), 1, 7, 29, 31, 90, 365, 3650} {
		f := fusionFreshnessFactor(Evidence{AgeDays: age}, cfg)
		if f >= prev || f < cfg.MinFreshnessFactor {
			t.Fatalf("age %v days: factor %v must be below %v and not below the floor %v", age, f, prev, cfg.MinFreshnessFactor)
		}
		prev = f
	}
}

// WHY. The old factor skipped every row a keyword leg found, so two contradicting keyword matches
// (an old and a corrected invoice address) never compared by age.
func TestFusionFreshness_NewerKeywordMatchRanksFirstAtEqualScore(t *testing.T) {
	fused, _ := NewFuser(DefaultFusionConfig()).FuseIn([]Evidence{
		{Content: "send invoices to billing@quillfern.example", SourceTier: TierSemantic, Score: 0.5, FTSScore: 1, AgeDays: 35},
		{Content: "invoices now go to accounts@quillfern.example", SourceTier: TierSemantic, Score: 0.5, FTSScore: 1, AgeDays: 3},
	}, nil)
	var newer, older Evidence
	for _, ev := range fused {
		if ev.AgeDays == 3 {
			newer = ev
		} else {
			older = ev
		}
	}
	if newer.FusionScore <= older.FusionScore {
		t.Fatalf("want the 3-day record above the 35-day one: %v vs %v", newer.FusionScore, older.FusionScore)
	}
}
