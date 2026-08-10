// Code organization: part of package llm, split from router.go (~500-line cap).

package llm

import (
	"strings"

	"roboticus/internal/core"
)

// Select picks the best model for a request based on message complexity.
func (r *Router) Select(req *Request) RouteTarget {
	models := r.Targets()
	if len(models) == 0 {
		return RouteTarget{Model: req.Model}
	}

	// Model override: bypass all routing logic.
	r.overrideMu.RLock()
	ov := r.override
	r.overrideMu.RUnlock()

	if ov != "" {
		// A named override routes even when it matches no configured target: the
		// caller asked for it explicitly, and silently scoring instead would defeat it.
		for _, m := range models {
			if m.Model == ov {
				return m
			}
		}
		return RouteTarget{Model: ov}
	}

	eligible := filterTargetsForRequest(models, req, r.toolAllowlist, r.toolBlocklist)

	// A configured pin outranks every scoring input, cost, latency, tier, metascore
	//, because an operator who names one model is stating intent, not offering a
	// hint. It is matched against the ELIGIBLE set rather than all targets, which is
	// what separates preference from capability: a pin cannot lift a ban the operator
	// themselves recorded, and cannot make a model serve tools it does not implement
	// (that request is a guaranteed 400, which assessTargetsForRequest already
	// refuses for unpinned models). When the pin is unusable the turn falls through
	// to the next eligible route and the incoherence is raised at startup and in the
	// UI via core.Config.PinBanConflicts, rather than failing the turn.
	if r.mode == core.RoutingModePrimary {
		for _, m := range eligible {
			// Identity, not string equality: RouteTarget.Model is always the BARE model name while
			// models.primary may be either spelling. `m.Model == r.primary` compared a bare name
			// with a full "provider/model" spec and so never matched, which made this whole pin
			// inert in production. See TargetMatchesModelSpec.
			if TargetMatchesModelSpec(m, r.primary) {
				return m
			}
		}
	}

	targets := eligible
	if len(targets) == 0 {
		targets = filterTargetsForRole(models, req)
	}
	if len(targets) == 0 {
		targets = models
	}

	// Round-robin: simple rotating selection across all models.
	if r.roundRobin {
		idx := r.roundRobinIdx.Add(1)
		return targets[idx%uint64(len(targets))]
	}

	// Metascore routing overrides heuristic selection when enabled.
	if r.MetascoreSelector != nil {
		if p := r.MetascoreSelector(targets, req); p != nil {
			for _, target := range targets {
				if target.Model == p.Model && target.Provider == p.Provider {
					return target
				}
			}
			return RouteTarget{Model: p.Model, Provider: p.Provider}
		}
	}

	complexity := estimateComplexity(req)
	targetTier := tierForComplexity(complexity)

	// Find best match for the target tier.
	var best *RouteTarget
	for i := range targets {
		m := &targets[i]

		// Local-first preference.
		if r.localFirst && m.IsLocal && m.Tier >= targetTier {
			return *m
		}

		if m.Tier == targetTier {
			if best == nil || (r.costAware && m.Cost < best.Cost) {
				best = m
			}
		}
	}

	// Fallback: find closest tier upward.
	if best == nil {
		for i := range targets {
			m := &targets[i]
			if m.Tier >= targetTier {
				if best == nil || m.Tier < best.Tier || (m.Tier == best.Tier && r.costAware && m.Cost < best.Cost) {
					best = m
				}
			}
		}
	}

	// Last resort: return first model.
	if best == nil {
		return targets[0]
	}
	return *best
}

func normalizeAgentRole(role string) string {
	switch strings.TrimSpace(strings.ToLower(role)) {
	case "subagent":
		return "subagent"
	default:
		return "orchestrator"
	}
}

func routeTargetEligibleForRole(target RouteTarget, role string) bool {
	if !liveRoutingAllowedForState(target.State) {
		return false
	}
	if !target.OrchestratorEligible && !target.SubagentEligible {
		return true
	}
	switch normalizeAgentRole(role) {
	case "subagent":
		return target.SubagentEligible
	default:
		return target.OrchestratorEligible
	}
}

func filterTargetsForRole(targets []RouteTarget, req *Request) []RouteTarget {
	if len(targets) == 0 {
		return nil
	}
	role := "orchestrator"
	if req != nil {
		role = normalizeAgentRole(req.AgentRole)
	}
	filtered := make([]RouteTarget, 0, len(targets))
	for _, target := range targets {
		if routeTargetEligibleForRole(target, role) {
			filtered = append(filtered, target)
		}
	}
	return filtered
}

type RouteTargetAssessment struct {
	Target           RouteTarget
	Model            string
	RoleEligible     bool
	ToolCapable      bool
	RequestEligible  bool
	ExclusionReasons []string
}

func assessTargetsForRequest(targets []RouteTarget, req *Request, allowlist, blocklist []string) []RouteTargetAssessment {
	if len(targets) == 0 {
		return nil
	}
	role := "orchestrator"
	if req != nil {
		role = normalizeAgentRole(req.AgentRole)
	}
	requireTools := req != nil && len(req.Tools) > 0
	assessments := make([]RouteTargetAssessment, 0, len(targets))

	for _, target := range targets {
		model := ModelSpecForTarget(target)
		if model == "" {
			model = target.Model
		}
		roleEligible := routeTargetEligibleForRole(target, role)
		toolCapable := true
		if requireTools {
			toolCapable = modelSupportsTools(target.Model, allowlist, blocklist)
		}
		reasons := make([]string, 0, 2)
		if !roleEligible {
			switch normalizeModelState(target.State) {
			case ModelStateDisabled:
				reasons = append(reasons, "policy_disabled")
			case ModelStateBenchmarkOnly:
				reasons = append(reasons, "benchmark_only")
			default:
				reasons = append(reasons, "role_ineligible")
			}
		}
		if roleEligible && requireTools && !toolCapable {
			reasons = append(reasons, "missing_tool_capability")
		}
		assessments = append(assessments, RouteTargetAssessment{
			Target:           target,
			Model:            model,
			RoleEligible:     roleEligible,
			ToolCapable:      toolCapable,
			ExclusionReasons: reasons,
		})
	}

	for i := range assessments {
		requestEligible := assessments[i].RoleEligible
		// Always exclude non-tool models from a tool-use turn — even when NO
		// tool-capable model is role-eligible. Routing tools to a non-tool model
		// guarantees a "does not support tools" 400 that the framework then
		// cascades down the chain; failing honestly ("no tool-capable model
		// available") is strictly better than a guaranteed-400 attempt.
		if requireTools {
			requestEligible = requestEligible && assessments[i].ToolCapable
		}
		assessments[i].RequestEligible = requestEligible
		if requireTools && assessments[i].RoleEligible && !assessments[i].ToolCapable {
			assessments[i].ExclusionReasons = appendIfMissing(assessments[i].ExclusionReasons, "missing_tool_capability")
		}
	}

	return assessments
}

func filterTargetsForRequest(targets []RouteTarget, req *Request, allowlist, blocklist []string) []RouteTarget {
	assessments := assessTargetsForRequest(targets, req, allowlist, blocklist)
	if len(assessments) == 0 {
		return nil
	}
	filtered := make([]RouteTarget, 0, len(assessments))
	for _, assessment := range assessments {
		if assessment.RequestEligible {
			filtered = append(filtered, assessment.Target)
		}
	}
	return filtered
}

// Complexity is a 0.0–1.0 score indicating how hard a request is.
