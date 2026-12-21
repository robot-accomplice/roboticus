// Code organization: part of package llm, split from profile.go (~500-line cap).

package llm

import "strings"

// selectBestProfile picks the highest-scoring available model. It skips models
// with Availability <= 0 (Rust: .filter(|p| p.availability > 0.0)) and providers
// blocked by an open circuit breaker, then returns the profile maximizing scoreFn.
// scoreFn is evaluated once per surviving candidate.
func selectBestProfile(profiles []ModelProfile, breakers *BreakerRegistry, scoreFn func(*ModelProfile) float64) *ModelProfile {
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

		score := scoreFn(p)
		if best == nil || score > bestScore {
			best = p
			bestScore = score
		}
	}
	return best
}

// SelectByMetascore picks the highest-metascore model, skipping blocked ones.
// Models with Availability <= 0 are always excluded (matching Rust's filter).
func SelectByMetascore(profiles []ModelProfile, breakers *BreakerRegistry) *ModelProfile {
	return selectBestProfile(profiles, breakers, func(p *ModelProfile) float64 {
		return p.Metascore()
	})
}

// selectByMetascoreWeightedWithBreakers picks the highest-scoring model using
// custom weights while also consulting circuit breakers and availability.
func selectByMetascoreWeightedWithBreakers(profiles []ModelProfile, weights RoutingWeights, breakers *BreakerRegistry) *ModelProfile {
	return selectBestProfile(profiles, breakers, func(p *ModelProfile) float64 {
		return p.MetascoreWith(weights)
	})
}

// isLowestPriorityLocal reports whether a profile is an UNSCORED local model — a local
// route that has not yet earned routing priority through measured quality (fewer than
// confidenceThreshold observations). Such a model is the always-available floor (e.g. the
// bundled chat host), usable but lowest-priority: it must not preempt a configured route
// until benchmarking/onboarding gives it a real score. Scored local models are NOT lowest
// priority — they keep the intended local-first cost/privacy preference.
func isLowestPriorityLocal(p ModelProfile) bool {
	return p.IsLocal && p.GlobalObservationCount < confidenceThreshold
}

// selectByMetascoreForRequest selects in two tiers so an unscored local floor never
// outranks any other available candidate (scored or not): it competes only among its own
// tier, chosen solely when no higher-priority route survives availability/breaker filtering
// — a genuine last resort, matching the bundled chat route's documented role and the
// product rule that an unscored model is the lowest-priority router option.
func selectByMetascoreForRequest(profiles []ModelProfile, weights RoutingWeights, breakers *BreakerRegistry, req *Request) *ModelProfile {
	var preferred, lastResort []ModelProfile
	for _, p := range profiles {
		if isLowestPriorityLocal(p) {
			lastResort = append(lastResort, p)
		} else {
			preferred = append(preferred, p)
		}
	}
	if best := pickByMetascoreForRequest(preferred, weights, breakers, req); best != nil {
		return best
	}
	return pickByMetascoreForRequest(lastResort, weights, breakers, req)
}

func pickByMetascoreForRequest(profiles []ModelProfile, weights RoutingWeights, breakers *BreakerRegistry, req *Request) *ModelProfile {
	if req == nil || req.TurnWeight == "" {
		return selectByMetascoreWeightedWithBreakers(profiles, weights, breakers)
	}

	complexity := requestRoutingComplexity(req)
	requestWeights := routingWeightsForRequest(weights, req.TurnWeight, requestRoutingIntent(req), req.TaskComplexity)

	return selectBestProfile(profiles, breakers, func(p *ModelProfile) float64 {
		score := p.BreakdownWithComplexity(complexity, false, requestWeights).FinalScore
		score *= routingFitnessModifier(*p, req, complexity)
		return score
	})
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
	}

	return normalizeRoutingWeights(weights)
}

func routingFitnessModifier(profile ModelProfile, req *Request, complexity float64) float64 {
	turnWeight := ""
	taskIntent := ""
	agentRole := "orchestrator"
	if req != nil {
		turnWeight = req.TurnWeight
		taskIntent = normalizeTaskIntent(req.TaskIntent)
		agentRole = normalizeAgentRole(req.AgentRole)
	}

	modifier := 1.0
	if agentRole == "orchestrator" {
		modifier *= orchestratorFitnessModifier(profile, turnWeight)
	}
	if profile.IsLocal {
		modifier *= localProfileFitnessModifier(profile)
	}
	modifier *= turnWeightFitnessModifier(profile, turnWeight, complexity)
	modifier *= taskIntentFitnessModifier(profile, taskIntent)
	return modifier
}

func orchestratorFitnessModifier(profile ModelProfile, turnWeight string) float64 {
	modifier := 1.0
	if normalizeModelState(profile.State) == ModelStateNiche && (turnWeight == "light" || turnWeight == "standard") {
		modifier *= 0.65
	}
	if modelHasReasonCode(profile, ReasonCodeUnderScrutiny) {
		modifier *= 0.75
	}
	if modelHasReasonCode(profile, ReasonCodeLatencyHeavy) || modelHasReasonCode(profile, ReasonCodeLatencyNonviable) {
		modifier *= turnWeightPenalty(turnWeight, 0.35, 0.60)
	}
	if modelHasReasonCode(profile, ReasonCodeProviderInstability) || modelHasReasonCode(profile, ReasonCodeHardwareMismatch) {
		modifier *= turnWeightPenalty(turnWeight, 0.30, 0.55)
	}
	return modifier
}

func turnWeightPenalty(turnWeight string, lightFactor, standardFactor float64) float64 {
	switch turnWeight {
	case "light":
		return lightFactor
	case "standard":
		return standardFactor
	default:
		return 1.0
	}
}

func localProfileFitnessModifier(profile ModelProfile) float64 {
	modifier := 1.0
	if profile.Availability < 0.70 {
		modifier *= 0.60
	}
	if profile.Speed < 0.15 {
		modifier *= 0.30
	} else if profile.Speed < 0.30 {
		modifier *= 0.55
	}
	return modifier
}

func turnWeightFitnessModifier(profile ModelProfile, turnWeight string, complexity float64) float64 {
	switch turnWeight {
	case "light":
		return lightTurnFitnessModifier(profile)
	case "standard":
		return standardTurnFitnessModifier(profile, complexity)
	case "heavy":
		return heavyTurnFitnessModifier(profile)
	default:
		return 1.0
	}
}

func lightTurnFitnessModifier(profile ModelProfile) float64 {
	modifier := 1.0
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
	return modifier
}

func standardTurnFitnessModifier(profile ModelProfile, complexity float64) float64 {
	modifier := 1.0
	if !profile.IsLocal {
		if complexity <= 0.35 && profile.Tier >= TierLarge {
			modifier *= 0.85
		}
		if complexity <= 0.45 && profile.Tier == TierFrontier {
			modifier *= 0.75
		}
		return modifier
	}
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
	return modifier
}

func heavyTurnFitnessModifier(profile ModelProfile) float64 {
	modifier := 1.0
	if profile.IsLocal && profile.Speed < 0.35 {
		modifier *= 0.65
	}
	if profile.Tier >= TierLarge {
		modifier *= 1.10
	}
	return modifier
}

func taskIntentFitnessModifier(profile ModelProfile, taskIntent string) float64 {
	modifier := 1.0
	switch taskIntent {
	case "conversational":
		if profile.Speed < 0.55 {
			modifier *= 0.75
		}
		if profile.Tier > TierMedium {
			modifier *= 0.90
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
