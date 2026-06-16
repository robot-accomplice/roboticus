// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"math"
	"testing"
)

// ---------------------------------------------------------------------------

func TestBuildModelProfiles_NilQualityDefaultsToHalf(t *testing.T) {
	targets := []RouteTarget{{Model: "m1", Provider: "p1"}}
	profiles := BuildModelProfiles(targets, nil, nil, nil, nil)
	if len(profiles) != 1 {
		t.Fatalf("expected 1 profile, got %d", len(profiles))
	}
	if profiles[0].Quality != 0.5 {
		t.Errorf("nil quality tracker should default to 0.5, got %f", profiles[0].Quality)
	}
}

func TestBuildModelProfiles_NilBreakersDefaultsToFullAvailability(t *testing.T) {
	targets := []RouteTarget{{Model: "m1", Provider: "p1"}}
	profiles := BuildModelProfiles(targets, nil, nil, nil, nil)
	if profiles[0].Availability != 1.0 {
		t.Errorf("nil breakers should default to 1.0 availability, got %f", profiles[0].Availability)
	}
}

func TestBuildModelProfiles_CircuitBreakerStates(t *testing.T) {
	tests := []struct {
		name           string
		setup          func(cb *CircuitBreaker)
		wantAvail      float64
		wantAvailRange [2]float64 // [min, max] inclusive, used if wantAvail < 0
	}{
		{name: "closed", setup: func(cb *CircuitBreaker) {}, wantAvail: 1.0},
		{name: "forced open", setup: func(cb *CircuitBreaker) { cb.ForceOpen() }, wantAvail: 0.0},
		{name: "half-open via capacity pressure", setup: func(cb *CircuitBreaker) {
			cb.SetCapacityPressure(true)
		}, wantAvail: 0.5},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			targets := []RouteTarget{{Model: "m", Provider: "prov"}}
			breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
			cb := breakers.Get("prov")
			tc.setup(cb)

			profiles := BuildModelProfiles(targets, nil, nil, nil, breakers)
			if profiles[0].Availability != tc.wantAvail {
				t.Errorf("availability = %f, want %f", profiles[0].Availability, tc.wantAvail)
			}
		})
	}
}

func TestBuildModelProfiles_CostNormalization(t *testing.T) {
	tests := []struct {
		name     string
		cost     float64
		wantCost float64
	}{
		{name: "zero cost", cost: 0.0, wantCost: 0.0},
		{name: "max cost ($0.0001/tok)", cost: 0.0001, wantCost: 1.0},
		{name: "over max capped", cost: 0.001, wantCost: 1.0},
		{name: "half max", cost: 0.00005, wantCost: 0.5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			targets := []RouteTarget{{Model: "m", Provider: "p", Cost: tc.cost}}
			profiles := BuildModelProfiles(targets, nil, nil, nil, nil)
			if math.Abs(profiles[0].Cost-tc.wantCost) > 0.01 {
				t.Errorf("cost = %f, want %f", profiles[0].Cost, tc.wantCost)
			}
		})
	}
}

func TestBuildModelProfiles_Confidence(t *testing.T) {
	tests := []struct {
		name      string
		obs       int
		wantConf  float64
		tolerance float64
	}{
		{name: "0 observations", obs: 0, wantConf: 0.6, tolerance: 0.01},
		{name: "5 observations", obs: 5, wantConf: 0.8, tolerance: 0.01},
		{name: "10 observations", obs: 10, wantConf: 1.0, tolerance: 0.01},
		{name: "20 observations", obs: 20, wantConf: 1.0, tolerance: 0.01},
		{name: "1 observation", obs: 1, wantConf: 0.64, tolerance: 0.01},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			qt := NewQualityTracker(100)
			for i := 0; i < tc.obs; i++ {
				qt.Record("model", 0.8)
			}
			targets := []RouteTarget{{Model: "model", Provider: "p"}}
			profiles := BuildModelProfiles(targets, qt, nil, nil, nil)
			if math.Abs(profiles[0].Confidence-tc.wantConf) > tc.tolerance {
				t.Errorf("confidence = %f, want %f (+/- %f)", profiles[0].Confidence, tc.wantConf, tc.tolerance)
			}
		})
	}
}

func TestBuildModelProfiles_NilQualityConfidenceDefault(t *testing.T) {
	targets := []RouteTarget{{Model: "m", Provider: "p"}}
	profiles := BuildModelProfiles(targets, nil, nil, nil, nil)
	if profiles[0].Confidence != 0.6 {
		t.Errorf("nil quality tracker confidence should be 0.6, got %f", profiles[0].Confidence)
	}
}

func TestBuildModelProfiles_LocalityMapping(t *testing.T) {
	targets := []RouteTarget{
		{Model: "local", Provider: "p1", IsLocal: true},
		{Model: "cloud", Provider: "p2", IsLocal: false},
	}
	profiles := BuildModelProfiles(targets, nil, nil, nil, nil)
	if profiles[0].Locality != 1.0 {
		t.Errorf("local model locality = %f, want 1.0", profiles[0].Locality)
	}
	if profiles[1].Locality != 0.0 {
		t.Errorf("cloud model locality = %f, want 0.0", profiles[1].Locality)
	}
}

// ---------------------------------------------------------------------------
// 5. End-to-end routing fitness suite
