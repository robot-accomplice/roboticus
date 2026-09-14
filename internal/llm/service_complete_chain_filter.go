// Code organization: part of package llm, split from service_complete.go (~500-line cap).
// Chain FILTERING -- narrowing an already-built provider chain to the candidates a given run may
// actually use -- as distinct from building the chain or attempting its candidates.
package llm

func (s *Service) filterInteractiveFallbackChain(req *Request, chain []providerModel) []providerModel {
	if s == nil || s.router == nil || len(chain) <= 1 || req == nil || req.NoEscalate {
		return chain
	}
	if normalizeAgentRole(req.AgentRole) != "orchestrator" {
		return chain
	}
	switch requestTurnWeightOrStandard(req) {
	case "light", "standard":
	default:
		return chain
	}

	targets := s.router.Targets()
	assessments := assessTargetsForRequest(targets, req, s.toolAllowlist, s.toolBlocklist)
	requestEligibility := make(map[string]bool, len(assessments)*3)
	for _, assessment := range assessments {
		keys := []string{
			assessment.Target.Provider + "/" + assessment.Target.Model,
			ModelSpecForTarget(assessment.Target),
			assessment.Target.Model,
			assessment.Model,
		}
		for _, key := range keys {
			if key = canonicalModelKey(key); key != "" {
				requestEligibility[key] = assessment.RequestEligible
			}
		}
	}

	allLatencyNonviable := true
	for _, pm := range chain {
		if !providerModelHasReasonCode(pm, targets, ReasonCodeLatencyNonviable) {
			allLatencyNonviable = false
			break
		}
	}
	if allLatencyNonviable {
		return chain
	}

	filtered := make([]providerModel, 0, len(chain))
	for i, pm := range chain {
		if i > 0 {
			key := canonicalModelKey(pm.provider + "/" + pm.model)
			if eligible, ok := requestEligibility[key]; ok && !eligible {
				continue
			}
			if providerModelHasReasonCode(pm, targets, ReasonCodeLatencyNonviable) {
				continue
			}
		}
		filtered = append(filtered, pm)
	}
	if len(filtered) == 0 {
		return chain
	}
	return filtered
}

func providerModelHasReasonCode(pm providerModel, targets []RouteTarget, code string) bool {
	for _, target := range targets {
		if target.Provider == pm.provider && target.Model == pm.model {
			return modelHasReasonCode(ModelProfile{ReasonCodes: target.ReasonCodes}, code)
		}
	}
	return false
}

// callerCancelled reports whether an inference attempt ended because the CALLER went away rather
// than because a provider failed.
//
// It is a named function so the classification is testable on its own: driving the whole attempt
// loop to reach one branch needs a router, an observation recorder and a live transport, and a
// test that heavy tends to be written once and then not extended when the rule changes.
//
// Deadline expiry is deliberately NOT included. A call that ran out of time genuinely failed to
// produce an answer, and the operator wants that loud; only an explicit cancellation means nobody
// is waiting for the result any more.
