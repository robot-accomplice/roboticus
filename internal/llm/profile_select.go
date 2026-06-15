// Code organization: part of package llm, split from profile.go (~500-line cap).

package llm

import "strings"

// SelectByMetascore picks the highest-metascore model, skipping blocked ones.
// Models with Availability <= 0 are always excluded (matching Rust's filter).
func SelectByMetascore(profiles []ModelProfile, breakers *BreakerRegistry) *ModelProfile {
	var best *ModelProfile
	var bestScore float64

	for i := range profiles {
		p := &profiles[i]

		// Skip unavailable models (Rust: .filter(|p| p.availability > 0.0)).
		if p.Availability <= 0 {
			continue
		}

		// Skip blocked providers via circuit breaker.
		if breakers != nil {
			cb := breakers.Get(p.Provider)
			if !cb.Allow() {
				continue
			}
		}

		score := p.Metascore()
		if best == nil || score > bestScore {
			best = p
			bestScore = score
		}
	}
	return best
}

// selectByMetascoreWeightedWithBreakers picks the highest-scoring model using
// custom weights while also consulting circuit breakers and availability.
func selectByMetascoreWeightedWithBreakers(profiles []ModelProfile, weights RoutingWeights, breakers *BreakerRegistry) *ModelProfile {
	var best *ModelProfile
	var bestScore float64

	for i := range profiles {
		p := &profiles[i]
		if p.Availability <= 0 {
			continue
		}
		if breakers != nil {
			cb := breakers.Get(p.Provider)
			if !cb.Allow() {
				continue
			}
		}
		score := p.MetascoreWith(weights)
		if best == nil || score > bestScore {
			best = p
			bestScore = score
		}
	}
	return best
}

func selectByMetascoreForRequest(profiles []ModelProfile, weights RoutingWeights, breakers *BreakerRegistry, req *Request) *ModelProfile {
	if req == nil || req.TurnWeight == "" {
		return selectByMetascoreWeightedWithBreakers(profiles, weights, breakers)
	}

	var best *ModelProfile
	var bestScore float64
	complexity := requestRoutingComplexity(req)
	requestWeights := routingWeightsForRequest(weights, req.TurnWeight, requestRoutingIntent(req), req.TaskComplexity)

	for i := range profiles {
		p := &profiles[i]
		if p.Availability <= 0 {
			continue
		}
		if breakers != nil {
			cb := breakers.Get(p.Provider)
			if !cb.Allow() {
				continue
			}
		}

		score := p.BreakdownWithComplexity(complexity, false, requestWeights).FinalScore
		score *= routingFitnessModifier(*p, req, complexity)
		if best == nil || score > bestScore {
			best = p
			bestScore = score
		}
	}
	return best
}

func routingWeightsForRequest(base RoutingWeights, turnWeight, taskIntent, taskComplexity string) RoutingWeights {
	var weights RoutingWeights
	switch turnWeight {
	case "light":
		weights = RoutingWeights{
			Efficacy:     0.15,
			Cost:         0.10,
			Availability: 0.30,
			Locality:     0.05,
			Confidence:   0.10,
			Speed:        0.30,
		}
	case "standard":
		weights = RoutingWeights{
			Efficacy:     0.30,
			Cost:         0.14,
			Availability: 0.22,
			Locality:     0.14,
			Confidence:   0.10,
			Speed:        0.10,
		}
	case "heavy":
		weights = RoutingWeights{
			Efficacy:     0.40,
			Cost:         0.10,
			Availability: 0.20,
			Locality:     0.05,
			Confidence:   0.15,
			Speed:        0.10,
		}
	default:
		weights = base
	}

	switch normalizeTaskIntent(taskIntent) {
	case "conversational":
		weights.Speed += 0.08
		weights.Availability += 0.06
		weights.Efficacy -= 0.05
		weights.Locality -= 0.03
		weights.Confidence -= 0.03
		weights.Cost -= 0.03
	case "question":
		if normalizeTaskComplexity(taskComplexity) == "simple" || normalizeTaskComplexity(taskComplexity) == "moderate" {
			weights.Speed += 0.04
			weights.Availability += 0.03
			weights.Efficacy -= 0.04
			weights.Cost -= 0.03
		}
	case "task":
		weights.Efficacy += 0.05
		weights.Availability += 0.05
		weights.Locality += 0.03
		weights.Cost -= 0.03
		weights.Speed -= 0.02
	case "code":
		weights.Efficacy += 0.08
		weights.Confidence += 0.06
		weights.Locality += 0.03
		weights.Speed -= 0.06
		weights.Cost -= 0.03
	case "creative":
		weights.Efficacy += 0.03
		weights.Speed += 0.02
		weights.Availability -= 0.02
	}

	return normalizeRoutingWeights(weights)
}

func routingFitnessModifier(profile ModelProfile, req *Request, complexity float64) float64 {
	modifier := 1.0
	turnWeight := ""
	taskIntent := ""
	agentRole := "orchestrator"
	if req != nil {
		turnWeight = req.TurnWeight
		taskIntent = normalizeTaskIntent(req.TaskIntent)
		agentRole = normalizeAgentRole(req.AgentRole)
	}

	switch normalizeModelState(profile.State) {
	case ModelStateNiche:
		if agentRole == "orchestrator" && (turnWeight == "light" || turnWeight == "standard") {
			modifier *= 0.65
		}
	}

	if agentRole == "orchestrator" {
		if modelHasReasonCode(profile, "under_scrutiny") {
			modifier *= 0.75
		}
		if modelHasReasonCode(profile, "latency_heavy") || modelHasReasonCode(profile, "latency_nonviable") {
			switch turnWeight {
			case "light":
				modifier *= 0.35
			case "standard":
				modifier *= 0.60
			}
		}
		if modelHasReasonCode(profile, "provider_instability") || modelHasReasonCode(profile, "hardware_mismatch") {
			switch turnWeight {
			case "light":
				modifier *= 0.30
			case "standard":
				modifier *= 0.55
			}
		}
	}

	if profile.IsLocal {
		if profile.Availability < 0.70 {
			modifier *= 0.60
		}
		if profile.Speed < 0.15 {
			modifier *= 0.30
		} else if profile.Speed < 0.30 {
			modifier *= 0.55
		}
	}

	switch turnWeight {
	case "light":
		if profile.Speed < 0.35 {
			modifier *= 0.20
		} else if profile.Speed < 0.55 {
			modifier *= 0.55
		}
		if profile.Availability < 0.75 {
			modifier *= 0.45
		}
		if profile.IsLocal && profile.Speed < 0.60 {
			modifier *= 0.60
		}
		if profile.Tier > TierMedium {
			modifier *= 0.75
		}
	case "standard":
		if profile.IsLocal {
			if profile.Speed < 0.45 {
				modifier *= 0.75
			}

			if profile.Availability >= 0.80 && profile.Speed >= 0.45 {
				switch {
				case profile.Tier <= TierMedium && complexity <= 0.55:
					modifier *= 1.25
				case profile.Tier == TierLarge && complexity <= 0.45 && profile.Speed >= 0.60:
					modifier *= 1.10
				}
			}
		} else {
			if complexity <= 0.35 && profile.Tier >= TierLarge {
				modifier *= 0.85
			}
			if complexity <= 0.45 && profile.Tier == TierFrontier {
				modifier *= 0.75
			}
		}
	case "heavy":
		if profile.IsLocal && profile.Speed < 0.35 {
			modifier *= 0.65
		}
		if profile.Tier >= TierLarge {
			modifier *= 1.10
		}
	}

	switch taskIntent {
	case "conversational":
		if profile.Speed < 0.55 {
			modifier *= 0.75
		}
		if profile.Tier > TierMedium {
			modifier *= 0.90
		}
	case "code":
		if complexity >= 0.45 && profile.Tier <= TierSmall {
			modifier *= 0.70
		}
		if profile.Quality < 0.60 {
			modifier *= 0.80
		}
	case "task":
		if profile.Availability < 0.75 {
			modifier *= 0.75
		}
	}

	return modifier
}

func modelHasReasonCode(profile ModelProfile, code string) bool {
	code = strings.TrimSpace(strings.ToLower(code))
	if code == "" {
		return false
	}
	for _, reason := range profile.ReasonCodes {
		if strings.TrimSpace(strings.ToLower(reason)) == code {
			return true
		}
	}
	return false
}

// SelectByMetascoreWeighted picks the highest-scoring model using custom weights.
// Unlike SelectByMetascore, this variant does not consult circuit breakers — the
// caller is responsible for filtering unavailable providers beforehand.
func SelectByMetascoreWeighted(profiles []ModelProfile, weights RoutingWeights) *ModelProfile {
	var best *ModelProfile
	var bestScore float64

	for i := range profiles {
		p := &profiles[i]
		score := p.MetascoreWith(weights)
		if best == nil || score > bestScore {
			best = p
			bestScore = score
		}
	}
	return best
}
