package llm

import (
	"math"
	"testing"
)

// ---------------------------------------------------------------------------
// 1. Metascore weight invariant tests
// ---------------------------------------------------------------------------

func TestMetascore_WeightsSum(t *testing.T) {
	// The weights are 0.35 + 0.25 + 0.20 + 0.10 + 0.10.
	// A profile with all dimensions at 1.0 should produce exactly 1.0.
	p := ModelProfile{
		Quality:      1.0,
		Availability: 1.0,
		Cost:         0.0, // cost is inverted: (1-cost), so 0.0 cost gives max contribution
		Locality:     1.0,
		Confidence:   1.0,
	}
	got := p.Metascore()
	if math.Abs(got-1.0) > 1e-12 {
		t.Fatalf("Metascore with all-max inputs = %f, want 1.0", got)
	}
}

func TestMetascore_QualityOnlyGivesExactWeight(t *testing.T) {
	p := ModelProfile{
		Quality:      1.0,
		Availability: 0.0,
		Cost:         1.0, // (1-1.0)=0
		Locality:     0.0,
		Confidence:   0.0,
	}
	got := p.Metascore()
	if math.Abs(got-0.35) > 1e-12 {
		t.Fatalf("Metascore(quality=1, rest=0) = %f, want 0.35", got)
	}
}

func TestMetascore_MonotonicallyIncreasingInEachDimension(t *testing.T) {
	base := ModelProfile{
		Quality:      0.5,
		Availability: 0.5,
		Cost:         0.5,
		Locality:     0.5,
		Confidence:   0.5,
	}
	baseScore := base.Metascore()

	// Increasing Quality should increase score.
	pQ := base
	pQ.Quality = 0.9
	if pQ.Metascore() <= baseScore {
		t.Error("increasing Quality did not increase Metascore")
	}

	// Increasing Availability should increase score.
	pA := base
	pA.Availability = 0.9
	if pA.Metascore() <= baseScore {
		t.Error("increasing Availability did not increase Metascore")
	}

	// Decreasing Cost should increase score (lower cost = better).
	pC := base
	pC.Cost = 0.1
	if pC.Metascore() <= baseScore {
		t.Error("decreasing Cost did not increase Metascore")
	}

	// Increasing Locality should increase score.
	pL := base
	pL.Locality = 0.9
	if pL.Metascore() <= baseScore {
		t.Error("increasing Locality did not increase Metascore")
	}

	// Increasing Confidence should increase score.
	pConf := base
	pConf.Confidence = 0.9
	if pConf.Metascore() <= baseScore {
		t.Error("increasing Confidence did not increase Metascore")
	}
}

func TestMetascore_RangeIsZeroToOne(t *testing.T) {
	// Test a large grid of input combinations.
	steps := []float64{0.0, 0.25, 0.5, 0.75, 1.0}
	for _, q := range steps {
		for _, a := range steps {
			for _, c := range steps {
				for _, l := range steps {
					for _, conf := range steps {
						p := ModelProfile{
							Quality:      q,
							Availability: a,
							Cost:         c,
							Locality:     l,
							Confidence:   conf,
						}
						s := p.Metascore()
						if s < 0 || s > 1.0+1e-12 {
							t.Fatalf("Metascore out of [0,1]: %f for q=%f a=%f c=%f l=%f conf=%f",
								s, q, a, c, l, conf)
						}
					}
				}
			}
		}
	}
}
