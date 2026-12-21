package llm

import "strings"

// ModelProfile aggregates runtime signals about a model's fitness for routing.
// All 6 dimensions correspond to the spider graph axes in the dashboard.
type ModelProfile struct {
	Model                   string    `json:"model"`
	Provider                string    `json:"provider"`
	Tier                    ModelTier `json:"tier"`
	IsLocal                 bool      `json:"is_local"`
	State                   string    `json:"state,omitempty"`
	ReasonCodes             []string  `json:"reason_codes,omitempty"`
	GlobalObservationCount  int       `json:"global_observation_count,omitempty"`
	IntentObservationCount  int       `json:"intent_observation_count,omitempty"`
	LatencyObservationCount int       `json:"latency_observation_count,omitempty"`
	MedianLatencyMS         int64     `json:"median_latency_ms,omitempty"`
	CapabilityEvidence      string    `json:"capability_evidence,omitempty"`
	Quality                 float64   `json:"quality"`      // 0-1, from QualityTracker (= Efficacy axis)
	Availability            float64   `json:"availability"` // 0-1, from circuit breaker state
	Cost                    float64   `json:"cost"`         // 0-1 normalized cost (lower = cheaper)
	Locality                float64   `json:"locality"`     // 1.0 = local, 0.0 = cloud
	Confidence              float64   `json:"confidence"`   // observation-count penalty
	Speed                   float64   `json:"speed"`        // 0-1, from LatencyTracker
}

// RoutingWeights holds the 6 user-configurable axis weights for metascore.
// These correspond to the routingProfile persisted in runtime_settings
// and the spider graph in the dashboard.
type RoutingWeights struct {
	Efficacy     float64
	Cost         float64
	Availability float64
	Locality     float64
	Confidence   float64
	Speed        float64
}

// DefaultRoutingWeights returns the default weight distribution.
func DefaultRoutingWeights() RoutingWeights {
	return RoutingWeights{
		Efficacy: 0.35, Cost: 0.20, Availability: 0.25,
		Locality: 0.10, Confidence: 0.10, Speed: 0.10,
	}
}

// Metascore computes a weighted composite score using default weights.
// Higher is better.
func (p ModelProfile) Metascore() float64 {
	return p.MetascoreWith(DefaultRoutingWeights())
}

// MetascoreWith computes a weighted composite score using custom weights.
// Cost is inverted: lower cost = higher score. All other axes: higher = better.
func (p ModelProfile) MetascoreWith(w RoutingWeights) float64 {
	return w.Efficacy*p.Quality +
		w.Availability*p.Availability +
		w.Cost*(1.0-p.Cost) +
		w.Locality*p.Locality +
		w.Confidence*p.Confidence +
		w.Speed*p.Speed
}

const confidenceThreshold = 10 // minimum observations before full confidence
const coldStartConfidenceFloor = 0.6

// BuildModelProfiles constructs profiles from runtime state.
func BuildModelProfiles(
	targets []RouteTarget,
	quality *QualityTracker,
	latency *LatencyTracker,
	capacity *CapacityTracker,
	breakers *BreakerRegistry,
) []ModelProfile {
	profiles := make([]ModelProfile, 0, len(targets))
	for _, t := range targets {
		p := ModelProfile{
			Model:       t.Model,
			Provider:    t.Provider,
			Tier:        t.Tier,
			IsLocal:     t.IsLocal,
			State:       t.State,
			ReasonCodes: append([]string(nil), t.ReasonCodes...),
		}

		// Quality from tracker.
		if quality != nil {
			p.Quality = quality.EstimatedQualityForTarget(t.Provider, t.Model)
		} else {
			p.Quality = 0.5
		}

		// Availability from circuit breaker.
		if breakers != nil {
			cb := breakers.Get(t.Provider)
			switch cb.State() {
			case CircuitClosed:
				p.Availability = 1.0
			case CircuitHalfOpen:
				p.Availability = 0.5
			default:
				p.Availability = 0.0
			}
		} else {
			p.Availability = 1.0
		}

		// Cost: normalize to 0-1 range (cap at $0.10/1K tokens).
		p.Cost = t.Cost / 0.0001
		if p.Cost > 1.0 {
			p.Cost = 1.0
		}
		if p.Cost < 0 {
			p.Cost = 0
		}

		// Locality.
		if t.IsLocal {
			p.Locality = 1.0
		}

		// Confidence: penalize cold-start models with few observations.
		if quality != nil {
			obs := quality.ObservationCountForTarget(t.Provider, t.Model)
			p.GlobalObservationCount = obs
			if obs >= confidenceThreshold {
				p.Confidence = 1.0
			} else {
				progress := float64(obs) / float64(confidenceThreshold)
				p.Confidence = coldStartConfidenceFloor + (1.0-coldStartConfidenceFloor)*progress
			}
		} else {
			p.Confidence = coldStartConfidenceFloor
		}
		p.CapabilityEvidence = capabilityEvidenceUnexercised

		// Speed: from latency tracker (6th spider graph axis).
		if latency != nil {
			p.Speed = latency.SpeedScoreForTarget(t.Provider, t.Model, 500, 5000)
			p.MedianLatencyMS = latency.MedianLatencyForTarget(t.Provider, t.Model)
			p.LatencyObservationCount = latency.ObservationCountForTarget(t.Provider, t.Model)
		} else {
			p.Speed = 0.5
		}

		profiles = append(profiles, p)
	}
	return profiles
}

const (
	capabilityEvidenceUnexercised       = "unexercised"
	capabilityEvidenceObservedGeneric   = "observed_generic"
	capabilityEvidenceObservedForIntent = "observed_for_intent"
	capabilityEvidenceUnprovenForIntent = "unproven_for_intent"
)

func applyIntentEvidence(profile *ModelProfile, intentClass string, iq *IntentQualityTracker) {
	if profile == nil {
		return
	}
	intentClass = strings.TrimSpace(intentClass)
	if intentClass == "" {
		profile.IntentObservationCount = 0
		switch {
		case profile.GlobalObservationCount > 0:
			profile.CapabilityEvidence = capabilityEvidenceObservedGeneric
		default:
			profile.CapabilityEvidence = capabilityEvidenceUnexercised
		}
		return
	}
	intentObs := 0
	if iq != nil {
		intentObs = iq.ObservationCountForIntentTarget(profile.Provider, profile.Model, intentClass)
	}
	profile.IntentObservationCount = intentObs
	switch {
	case intentObs > 0:
		profile.CapabilityEvidence = capabilityEvidenceObservedForIntent
		progress := min64(float64(intentObs)/float64(confidenceThreshold), 1.0)
		profile.Confidence *= 0.70 + (0.30 * progress)
	case profile.GlobalObservationCount > 0:
		profile.CapabilityEvidence = capabilityEvidenceUnprovenForIntent
		progress := min64(float64(profile.GlobalObservationCount)/float64(confidenceThreshold), 1.0)
		profile.Confidence *= 0.55 + (0.20 * progress)
	default:
		profile.CapabilityEvidence = capabilityEvidenceUnexercised
		profile.Confidence *= 0.45
	}
}

func capabilityEvidenceRecommendation(profile ModelProfile, intentClass string) string {
	intentClass = strings.TrimSpace(intentClass)
	switch profile.CapabilityEvidence {
	case capabilityEvidenceObservedForIntent, capabilityEvidenceObservedGeneric:
		return ""
	case capabilityEvidenceUnprovenForIntent:
		if intentClass == "" {
			return "Exercise this model on representative operator turns before expecting it to route confidently."
		}
		return "Exercise this model on " + intentClass + " turns before expecting it to route confidently for that capability."
	case capabilityEvidenceUnexercised:
		if intentClass == "" {
			return "This model has no runtime evidence yet. Exercise it before expecting it to participate in live routing."
		}
		return "This model has not been exercised for " + intentClass + ". Run a focused exercise before expecting it to participate in live routing for that capability."
	default:
		return ""
	}
}
