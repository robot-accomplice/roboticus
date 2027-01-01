package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"roboticus/internal/db"
)

// RoutingProfileSettingKey is the runtime_settings key that holds the operator's routing
// profile. The DB row is the profile's only home: the router loads it at boot and every
// write goes through SaveRoutingProfile (KOP-437).
const RoutingProfileSettingKey = "routing_profile"

// routingProfileDecimals is the precision the normalized weights are rounded to.
const routingProfileDecimals = 1000

var (
	// ErrRoutingWeightNegative rejects a profile with any negative weight.
	ErrRoutingWeightNegative = errors.New("weights must be non-negative")
	// ErrRoutingWeightsZero rejects a profile whose weights are all zero.
	ErrRoutingWeightsZero = errors.New("at least one weight must be positive")
)

// RoutingProfile is the wire and storage form of RoutingWeights, with lowercase keys.
// RoutingWeights keeps its untagged form because routing evidence and eval records
// already serialize it.
type RoutingProfile struct {
	Efficacy     float64 `json:"efficacy"`
	Cost         float64 `json:"cost"`
	Availability float64 `json:"availability"`
	Locality     float64 `json:"locality"`
	Confidence   float64 `json:"confidence"`
	Speed        float64 `json:"speed"`
}

// RoutingProfileOf converts router weights to the wire form.
func RoutingProfileOf(w RoutingWeights) RoutingProfile {
	return RoutingProfile(w)
}

// Weights converts the wire form to router weights.
func (p RoutingProfile) Weights() RoutingWeights {
	return RoutingWeights(p)
}

// NormalizeRoutingProfile scales the weights to sum to 1, rounded to three decimals, and puts
// the rounding residual on the largest weight so the sum stays exact.
func NormalizeRoutingProfile(w RoutingWeights) (RoutingWeights, error) {
	fields := []*float64{&w.Efficacy, &w.Cost, &w.Availability, &w.Locality, &w.Confidence, &w.Speed}
	sum := 0.0
	for _, f := range fields {
		if *f < 0 {
			return RoutingWeights{}, ErrRoutingWeightNegative
		}
		sum += *f
	}
	if sum == 0 {
		return RoutingWeights{}, ErrRoutingWeightsZero
	}
	rounded := 0.0
	var largest *float64
	for _, f := range fields {
		*f = math.Round(*f/sum*routingProfileDecimals) / routingProfileDecimals
		rounded += *f
		if largest == nil || *f >= *largest {
			largest = f
		}
	}
	*largest = math.Round((*largest+1-rounded)*routingProfileDecimals) / routingProfileDecimals
	return w, nil
}

// LoadRoutingProfile reads the persisted profile. ok is false when no usable profile is
// stored, so callers can tell an operator-set profile from the defaults.
func LoadRoutingProfile(ctx context.Context, store *db.Store) (RoutingWeights, bool) {
	if store == nil {
		return RoutingWeights{}, false
	}
	var raw string
	if err := db.NewRouteQueries(store).GetRuntimeSetting(ctx, RoutingProfileSettingKey).Scan(&raw); err != nil {
		return RoutingWeights{}, false
	}
	var p RoutingProfile
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return RoutingWeights{}, false
	}
	return p.Weights(), true
}

// SaveRoutingProfile normalizes w, persists it, and applies it to the live router when one is
// given. It returns the normalized weights.
func SaveRoutingProfile(ctx context.Context, store *db.Store, router *Router, w RoutingWeights) (RoutingWeights, error) {
	normalized, err := NormalizeRoutingProfile(w)
	if err != nil {
		return RoutingWeights{}, err
	}
	data, err := json.Marshal(RoutingProfileOf(normalized))
	if err != nil {
		return RoutingWeights{}, fmt.Errorf("marshal routing profile: %w", err)
	}
	if err := db.NewRouteQueries(store).UpsertRuntimeSetting(ctx, RoutingProfileSettingKey, string(data)); err != nil {
		return RoutingWeights{}, fmt.Errorf("persist routing profile: %w", err)
	}
	if router != nil {
		router.SetRoutingWeights(&normalized)
	}
	return normalized, nil
}
