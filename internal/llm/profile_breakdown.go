// Code organization: part of package llm, split from profile.go (~500-line cap).

package llm

// MetascoreBreakdown holds the RAW per-axis dimension scores [0, 1] for a model,
// plus the weighted final score. Each dimension field is the raw score for that
// axis — NOT the weighted contribution. This matches the Rust reference format
// and enables per-model, per-dimension relative scoring for dashboard display.
type MetascoreBreakdown struct {
	// Efficacy is the raw quality/accuracy score [0, 1]. From QualityTracker.
	Efficacy float64 `json:"efficacy"`
	// Cost is normalized inverse cost [0, 1]. 1.0 = free, 0.0 = most expensive.
	Cost float64 `json:"cost"`
	// Availability is breaker health * capacity headroom [0, 1].
	Availability float64 `json:"availability"`
	// Locality is task-complexity-adjusted local preference [0, 1].
	Locality float64 `json:"locality"`
	// Confidence is cold-start penalty [0.6, 1.0]. 1.0 = sufficient observations.
	Confidence float64 `json:"confidence"`
	// Speed is measured latency score [0, 1]. 1.0 = fastest.
	Speed float64 `json:"speed"`
	// SessionPenalty is the in-session performance penalty [0, 0.5].
	// Applied as: final_score *= (1.0 - session_penalty).
	SessionPenalty float64 `json:"session_penalty"`
	// FinalScore is the weighted combination of all dimensions.
	FinalScore float64 `json:"final_score"`
}

// Total returns the final weighted score (alias for FinalScore).
func (b MetascoreBreakdown) Total() float64 {
	return b.FinalScore
}

// Breakdown computes the full metascore breakdown with raw dimension scores
// and a weighted final score. This matches the Rust reference's
// ModelProfile::metascore() method.
//
// The complexity parameter [0, 1] affects the locality dimension:
// simple tasks favor local models, complex tasks favor cloud.
// If costAware is true, cost weight increases at the expense of efficacy.
func (p ModelProfile) Breakdown(w RoutingWeights) MetascoreBreakdown {
	return p.BreakdownWithComplexity(0.5, false, w)
}

// BreakdownWithComplexity computes the full metascore breakdown with
// task-complexity-aware locality scoring and optional cost awareness.
func (p ModelProfile) BreakdownWithComplexity(complexity float64, costAware bool, w RoutingWeights) MetascoreBreakdown {
	// Efficacy: raw quality score [0, 1].
	efficacy := p.Quality
	if efficacy < 0 {
		efficacy = 0
	}
	if efficacy > 1 {
		efficacy = 1
	}

	// Cost: sigmoid-normalized inverse. Free → 1.0, expensive → ~0.0.
	// Combined per-1k cost = Cost field * 0.1 (denormalize from profile).
	cost := 1.0 - p.Cost // p.Cost is already 0-1 where 0=free, 1=expensive
	if cost < 0 {
		cost = 0
	}

	// Availability: product of breaker health and capacity headroom.
	availability := p.Availability

	// Locality: local models get a bonus for simple tasks, cloud for complex.
	var locality float64
	if p.Locality == 1.0 {
		// Local model: advantage fades with complexity
		locality = max64(0, 1.0-complexity*0.4)
	} else {
		// Cloud model: advantage grows with complexity
		locality = min64(1.0, complexity*0.4)
	}

	// Speed: from measured latency observations [0, 1].
	speed := p.Speed

	// Confidence: from observation count.
	confidence := p.Confidence

	// Weight selection (matches Rust reference).
	wEff, wCost, wSpeed, wAvail, wLocal := w.Efficacy, w.Cost, w.Speed, w.Availability, w.Locality
	if costAware {
		wEff = 0.25
		wCost = 0.25
		wSpeed = 0.10
		wAvail = 0.20
		wLocal = 0.10
	}

	rawScore := wEff*efficacy +
		wCost*cost +
		wSpeed*speed +
		wAvail*availability +
		wLocal*locality

	finalScore := rawScore * confidence

	return MetascoreBreakdown{
		Efficacy:     efficacy,
		Cost:         cost,
		Availability: availability,
		Locality:     locality,
		Confidence:   confidence,
		Speed:        speed,
		FinalScore:   finalScore,
	}
}

func max64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
