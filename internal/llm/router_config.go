// Code organization: part of package llm, split from router.go (~500-line cap).

package llm

import "strings"

// SetToolSupportPolicy installs the allow/block lists used to exclude models
// that cannot satisfy tool-bearing turns during routing rather than only at the
// later execution seam.
func (r *Router) SetToolSupportPolicy(allowlist, blocklist []string) {
	r.modelsMu.Lock()
	defer r.modelsMu.Unlock()
	r.toolAllowlist = append([]string(nil), allowlist...)
	r.toolBlocklist = append([]string(nil), blocklist...)
}

// Targets returns a copy of the configured routing targets.
// Used by trace annotations to record which models were considered.
func (r *Router) Targets() []RouteTarget {
	r.modelsMu.RLock()
	defer r.modelsMu.RUnlock()
	out := make([]RouteTarget, len(r.models))
	copy(out, r.models)
	return out
}

// ApplyModelPolicies updates lifecycle-state fields on the configured targets.
// Role eligibility is preserved; only model policy data is replaced.
func (r *Router) ApplyModelPolicies(policies map[string]ModelPolicy) {
	r.modelsMu.Lock()
	defer r.modelsMu.Unlock()
	updated := make([]RouteTarget, len(r.models))
	copy(updated, r.models)
	for i := range updated {
		policy := effectiveModelPolicy(updated[i].Model, policies)
		updated[i].State = policy.State
		updated[i].PrimaryReasonCode = policy.PrimaryReasonCode
		updated[i].ReasonCodes = append([]string(nil), policy.ReasonCodes...)
		updated[i].HumanReason = policy.HumanReason
		updated[i].EvidenceRefs = append([]string(nil), policy.EvidenceRefs...)
		updated[i].PolicySource = policy.Source
	}
	r.models = updated
}

// SetOverride forces all subsequent Select calls to return the given model,
// bypassing all routing logic.
func (r *Router) SetOverride(model string) {
	r.overrideMu.Lock()
	r.override = model
	r.overrideMu.Unlock()
}

// ClearOverride removes the model override, restoring normal routing.
func (r *Router) ClearOverride() {
	r.overrideMu.Lock()
	r.override = ""
	r.overrideMu.Unlock()
}

// SetRoutingWeights updates the user-configured axis weights used by metascore
// routing. Pass nil to revert to DefaultRoutingWeights. Thread-safe.
func (r *Router) SetRoutingWeights(w *RoutingWeights) {
	r.overrideMu.Lock()
	r.routingWeights = w
	r.overrideMu.Unlock()
}

// GetRoutingWeights returns a copy of the current routing weights. Thread-safe.
func (r *Router) GetRoutingWeights() RoutingWeights {
	r.overrideMu.RLock()
	defer r.overrideMu.RUnlock()
	if r.routingWeights != nil {
		return *r.routingWeights
	}
	return DefaultRoutingWeights()
}

// EnableMetascoreRouting activates runtime-feedback-driven model selection.
// The selector reads user-configured routing weights (set via SetRoutingWeights)
// at each invocation so that dashboard changes take effect immediately.
func (r *Router) EnableMetascoreRouting(quality *QualityTracker, latency *LatencyTracker, capacity *CapacityTracker, breakers *BreakerRegistry) {
	r.MetascoreSelector = func(targets []RouteTarget, req *Request) *ModelProfile {
		profiles := BuildModelProfiles(targets, quality, latency, capacity, breakers)
		intentClass := requestIntentClass(req)
		if intentClass != "" && r.intentQuality != nil {
			for i := range profiles {
				profiles[i].Quality = r.intentQuality.EstimatedQualityForIntentTarget(profiles[i].Provider, profiles[i].Model, intentClass)
				applyIntentEvidence(&profiles[i], intentClass, r.intentQuality)
			}
		} else {
			for i := range profiles {
				applyIntentEvidence(&profiles[i], intentClass, r.intentQuality)
			}
		}
		profiles = filterProfilesForCapabilityEvidence(profiles, req, r.accuracyMinObs)
		profiles = filterProfilesForAccuracyFloor(profiles, r.accuracyFloor, r.accuracyMinObs)
		profiles = filterProfilesForLatencyBudget(profiles, r.latencyBudgetMs, r.accuracyMinObs)
		profiles = filterProfilesForInteractiveLatencyViability(profiles, req)
		w := r.GetRoutingWeights()
		return selectByMetascoreForRequest(profiles, w, breakers, req)
	}
}

func filterProfilesForAccuracyFloor(profiles []ModelProfile, floor float64, minObs int) []ModelProfile {
	if len(profiles) == 0 || floor <= 0 {
		return profiles
	}
	filtered := make([]ModelProfile, 0, len(profiles))
	for _, profile := range profiles {
		if profile.Availability <= 0 {
			continue
		}
		if profileHasEnoughQualityEvidence(profile, minObs) && profile.Quality < floor {
			continue
		}
		filtered = append(filtered, profile)
	}
	if len(filtered) == 0 {
		return profiles
	}
	return filtered
}

func profileHasEnoughQualityEvidence(profile ModelProfile, minObs int) bool {
	if minObs <= 0 {
		minObs = defaultRoutingEvidenceMinObs
	}
	if profile.IntentObservationCount >= minObs || profile.GlobalObservationCount >= minObs {
		return true
	}
	return profile.IntentObservationCount >= defaultRoutingEvidenceMinObs
}

func filterProfilesForLatencyBudget(profiles []ModelProfile, budgetMs int64, minObs int) []ModelProfile {
	if len(profiles) == 0 || budgetMs <= 0 {
		return profiles
	}
	filtered := make([]ModelProfile, 0, len(profiles))
	for _, profile := range profiles {
		if profile.Availability <= 0 {
			continue
		}
		if profile.LatencyObservationCount >= minObs && profile.MedianLatencyMS > budgetMs {
			continue
		}
		filtered = append(filtered, profile)
	}
	if len(filtered) == 0 {
		return profiles
	}
	return filtered
}

func filterProfilesForInteractiveLatencyViability(profiles []ModelProfile, req *Request) []ModelProfile {
	if len(profiles) == 0 || req == nil {
		return profiles
	}
	if normalizeAgentRole(req.AgentRole) != "orchestrator" {
		return profiles
	}
	switch requestTurnWeightOrStandard(req) {
	case "light", "standard":
	default:
		return profiles
	}

	filtered := make([]ModelProfile, 0, len(profiles))
	for _, profile := range profiles {
		if profile.Availability <= 0 {
			continue
		}
		if modelHasReasonCode(profile, ReasonCodeLatencyNonviable) {
			continue
		}
		filtered = append(filtered, profile)
	}
	if len(filtered) == 0 {
		return profiles
	}
	return filtered
}

func requestTurnWeightOrStandard(req *Request) string {
	if req == nil || strings.TrimSpace(req.TurnWeight) == "" {
		return "standard"
	}
	return strings.ToLower(strings.TrimSpace(req.TurnWeight))
}

func filterProfilesForCapabilityEvidence(profiles []ModelProfile, req *Request, minObs int) []ModelProfile {
	if len(profiles) == 0 || req == nil {
		return profiles
	}
	intentObserved := make([]ModelProfile, 0, len(profiles))
	intentSufficient := make([]ModelProfile, 0, len(profiles))
	for _, profile := range profiles {
		if profile.CapabilityEvidence == "observed_for_intent" {
			intentObserved = append(intentObserved, profile)
			if profileHasEnoughIntentEvidence(profile, minObs) {
				intentSufficient = append(intentSufficient, profile)
			}
		}
	}
	if len(intentSufficient) > 0 {
		return intentSufficient
	}
	if len(intentObserved) > 0 {
		return intentObserved
	}
	observed := make([]ModelProfile, 0, len(profiles))
	for _, profile := range profiles {
		if profile.CapabilityEvidence != capabilityEvidenceUnexercised {
			observed = append(observed, profile)
		}
	}
	if len(observed) > 0 {
		return observed
	}
	return profiles
}

func profileHasEnoughIntentEvidence(profile ModelProfile, minObs int) bool {
	if minObs <= 0 {
		minObs = defaultRoutingEvidenceMinObs
	}
	if profile.IntentObservationCount >= minObs {
		return true
	}
	return profile.IntentObservationCount >= defaultRoutingEvidenceMinObs
}

// SetIntentQualityTracker installs the per-intent quality tracker used by
// request-aware metascore routing. Thread safety requirements match the rest
// of the router wiring: this is set during service construction or tests.
func (r *Router) SetIntentQualityTracker(iq *IntentQualityTracker) {
	r.intentQuality = iq
}
