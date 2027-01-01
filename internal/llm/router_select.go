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
	if ov := r.currentOverride(); ov != "" {
		return findOverrideTarget(models, ov)
	}

	eligible := filterTargetsForRequest(models, req, r.toolAllowlist, r.toolBlocklist)

	// A configured pin outranks every scoring input, cost, latency, tier, metascore,
	// because an operator who names one model is stating intent, not offering a hint.
	// It is matched against the ELIGIBLE set rather than all targets, which separates
	// preference from capability. When the pin is unusable the turn falls through to
	// the next eligible route and the incoherence is raised via PinBanConflicts.
	if r.mode == core.RoutingModePrimary {
		if pinned, ok := findPrimaryPinTarget(eligible, r.primary); ok {
			return pinned
		}
	}

	targets := resolveCandidateTargets(eligible, models, req)
	if r.roundRobin {
		idx := r.roundRobinIdx.Add(1)
		return targets[idx%uint64(len(targets))]
	}
	if chosen, ok := r.selectWithMetascore(targets, req); ok {
		return chosen
	}

	targetTier := tierForComplexity(estimateComplexity(req))
	return selectTargetByTier(targets, targetTier, r.localFirst, r.costAware)
}

func (r *Router) currentOverride() string {
	r.overrideMu.RLock()
	defer r.overrideMu.RUnlock()
	return r.override
}

func findOverrideTarget(models []RouteTarget, ov string) RouteTarget {
	// A named override routes even when it matches no configured target: the
	// caller asked for it explicitly, and silently scoring instead would defeat it.
	for _, m := range models {
		if m.Model == ov {
			return m
		}
	}
	return RouteTarget{Model: ov}
}

func findPrimaryPinTarget(eligible []RouteTarget, primary string) (RouteTarget, bool) {
	for _, m := range eligible {
		// Identity, not string equality: RouteTarget.Model is always the BARE model name while
		// models.primary may be either spelling. See TargetMatchesModelSpec.
		if TargetMatchesModelSpec(m, primary) {
			return m, true
		}
	}
	return RouteTarget{}, false
}

func resolveCandidateTargets(eligible, models []RouteTarget, req *Request) []RouteTarget {
	if len(eligible) > 0 {
		return eligible
	}
	if roleTargets := filterTargetsForRole(models, req); len(roleTargets) > 0 {
		return roleTargets
	}
	return models
}

func (r *Router) selectWithMetascore(targets []RouteTarget, req *Request) (RouteTarget, bool) {
	if r.MetascoreSelector == nil {
		return RouteTarget{}, false
	}
	p := r.MetascoreSelector(targets, req)
	if p == nil {
		return RouteTarget{}, false
	}
	for _, target := range targets {
		if target.Model == p.Model && target.Provider == p.Provider {
			return target, true
		}
	}
	return RouteTarget{Model: p.Model, Provider: p.Provider}, true
}

func selectTargetByTier(targets []RouteTarget, targetTier ModelTier, localFirst, costAware bool) RouteTarget {
	var best *RouteTarget
	for i := range targets {
		m := &targets[i]
		if localFirst && m.IsLocal && m.Tier >= targetTier {
			return *m
		}
		if m.Tier == targetTier && (best == nil || (costAware && m.Cost < best.Cost)) {
			best = m
		}
	}
	if best != nil {
		return *best
	}
	if upward := selectClosestUpwardTier(targets, targetTier, costAware); upward != nil {
		return *upward
	}
	return targets[0]
}

func selectClosestUpwardTier(targets []RouteTarget, targetTier ModelTier, costAware bool) *RouteTarget {
	var best *RouteTarget
	for i := range targets {
		m := &targets[i]
		if m.Tier < targetTier {
			continue
		}
		if best == nil || m.Tier < best.Tier || (m.Tier == best.Tier && costAware && m.Cost < best.Cost) {
			best = m
		}
	}
	return best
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
