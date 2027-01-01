package llm

import (
	"context"
	"errors"
	"math"
	"testing"
)

// KOP-437: the routing profile had two homes. The dashboard wrote models.routing.profile to
// roboticus.toml, which no router ever read, while the router loaded runtime_settings at boot.
// An operator's applied profile therefore never changed routing. SaveRoutingProfile is the
// one write path: it normalizes, persists to the DB, and applies to the live router, and a
// restarted service loads the same weights.
func TestSaveRoutingProfile_PersistsAppliesAndSurvivesRestart(t *testing.T) {
	store := tempStore(t)
	svc, err := NewService(ServiceConfig{}, store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	saved, err := SaveRoutingProfile(context.Background(), store, svc.Router(),
		RoutingWeights{Efficacy: 3, Cost: 1, Availability: 1, Locality: 0.5, Confidence: 0.5, Speed: 1})
	if err != nil {
		t.Fatalf("SaveRoutingProfile: %v", err)
	}
	sum := saved.Efficacy + saved.Cost + saved.Availability + saved.Locality + saved.Confidence + saved.Speed
	if math.Abs(sum-1) > 1e-9 {
		t.Fatalf("saved weights sum to %v, want 1: the profile was not normalized", sum)
	}
	if got := svc.Router().GetRoutingWeights(); got != saved {
		t.Fatalf("live router weights = %+v, want the saved profile %+v", got, saved)
	}

	loaded, ok := LoadRoutingProfile(context.Background(), store)
	if !ok || loaded != saved {
		t.Fatalf("LoadRoutingProfile = %+v, %v; want %+v from the DB", loaded, ok, saved)
	}

	restarted, err := NewService(ServiceConfig{}, store)
	if err != nil {
		t.Fatalf("NewService after restart: %v", err)
	}
	if got := restarted.Router().GetRoutingWeights(); got != saved {
		t.Fatalf("restarted router weights = %+v, want the persisted profile %+v", got, saved)
	}
}

func TestLoadRoutingProfile_NoRowReportsAbsent(t *testing.T) {
	if _, ok := LoadRoutingProfile(context.Background(), tempStore(t)); ok {
		t.Fatal("LoadRoutingProfile reported a profile on an empty DB; callers would show it as operator-set")
	}
}

func TestNormalizeRoutingProfile_RejectsUnusableWeights(t *testing.T) {
	if _, err := NormalizeRoutingProfile(RoutingWeights{Efficacy: 1, Cost: -0.1}); !errors.Is(err, ErrRoutingWeightNegative) {
		t.Fatalf("negative weight error = %v, want ErrRoutingWeightNegative", err)
	}
	if _, err := NormalizeRoutingProfile(RoutingWeights{}); !errors.Is(err, ErrRoutingWeightsZero) {
		t.Fatalf("all-zero error = %v, want ErrRoutingWeightsZero", err)
	}
}
