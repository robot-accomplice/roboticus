// Code organization: part of package llm, split from service.go (~500-line cap).

package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"strings"
)

func ModelSpecForTarget(target RouteTarget) string {
	return executionModelSpec(target.Provider, target.Model)
}

// RecordModelSelection persists a model selection event to the database.
// Matches Rust's record_model_selection_event.
func (s *Service) RecordModelSelection(ctx context.Context, turnID, sessionID, agentID, channel, selectedModel, strategy, userExcerpt string, candidates []string, metascoreJSON string, featuresJSON string) {
	if s.store == nil {
		return
	}
	primary := s.primary
	excerpt := userExcerpt
	if len(excerpt) > 200 {
		excerpt = excerpt[:200]
	}
	if _, err := s.store.ExecContext(ctx,
		`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, metascore_json, features_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, datetime('now'))
		 ON CONFLICT(id) DO UPDATE SET
		   session_id = excluded.session_id,
		   agent_id = excluded.agent_id,
		   channel = excluded.channel,
		   selected_model = excluded.selected_model,
		   strategy = excluded.strategy,
		   primary_model = excluded.primary_model,
		   user_excerpt = excluded.user_excerpt,
		   candidates_json = excluded.candidates_json,
		   metascore_json = excluded.metascore_json,
		   features_json = excluded.features_json,
		   created_at = datetime('now')`,
		fmt.Sprintf("mse-%s", turnID), turnID, sessionID, agentID, channel,
		selectedModel, strategy, primary, excerpt, mustJSON(candidates), nullIfEmpty(metascoreJSON), nullIfEmpty(featuresJSON),
	); err != nil {
		s.errBus.ReportIfErr(err, "llm", "record_selection_event", core.SevDebug)
	}
}

func (s *Service) recordModelSelectionFromRequest(ctx context.Context, req *Request, selectedModel, strategy string) {
	if s.store == nil || req == nil || selectedModel == "" {
		return
	}
	turnID := core.TurnIDFromCtx(ctx)
	sessionID := core.SessionIDFromCtx(ctx)
	channel := core.ChannelLabelFromCtx(ctx)
	// Session-less / background selections (distiller, turn-analysis, interview, any
	// off-pipeline caller) carry no turn or session in ctx. They used to early-return
	// here, so the router's decision for a context-free call was NEVER audited (Rule 14:
	// prod had 209 selection events, 0 with an empty turn_id — total blindness). Substitute
	// unique sentinels so the pick is recorded. The event id is "mse-<turnID>" with an
	// ON CONFLICT upsert, so a CONSTANT background turnID would collapse every background
	// event into one row — the sentinel turnID must be unique per event, hence db.NewID().
	if turnID == "" {
		turnID = "bg-" + db.NewID()
		if strings.TrimSpace(strategy) == "" {
			strategy = "routed-background"
		} else {
			strategy += "-background"
		}
	}
	if sessionID == "" {
		sessionID = "background"
	}
	if channel == "" {
		channel = "background"
	}
	candidates := make([]string, 0, len(s.router.Targets()))
	for _, rt := range filterTargetsForRole(s.router.Targets(), req) {
		if model := ModelSpecForTarget(rt); model != "" {
			candidates = append(candidates, model)
		}
	}
	if len(candidates) == 0 {
		for _, rt := range s.router.Targets() {
			if model := ModelSpecForTarget(rt); model != "" {
				candidates = append(candidates, model)
			}
		}
	}
	metascoreJSON, featuresJSON := s.routingEvidence(req, selectedModel)
	s.RecordModelSelection(ctx, turnID, sessionID, "", channel, selectedModel, strategy, lastUserExcerpt(req), candidates, metascoreJSON, featuresJSON)
}

func (s *Service) routingEvidence(req *Request, selectedModel string) (string, string) {
	if s == nil || s.router == nil || req == nil {
		return "", ""
	}
	rows, features := s.routingAssessment(req, selectedModel)
	return mustJSON(rows), mustJSON(features)
}

func routeTargetForProfile(targets []RouteTarget, profile ModelProfile) RouteTarget {
	for _, target := range targets {
		if target.Model == profile.Model && target.Provider == profile.Provider {
			return target
		}
	}
	return RouteTarget{Model: profile.Model, Provider: profile.Provider}
}

func routeTargetAssessmentForProfile(byModel map[string]RouteTargetAssessment, target RouteTarget, profile ModelProfile) RouteTargetAssessment {
	keys := []string{
		canonicalModelKey(ModelSpecForTarget(target)),
		canonicalModelKey(target.Model),
		canonicalModelKey(profile.Provider + "/" + profile.Model),
		canonicalModelKey(profile.Model),
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		if assessment, ok := byModel[key]; ok {
			return assessment
		}
	}
	return RouteTargetAssessment{Target: target, Model: profile.Model, RoleEligible: routeTargetEligibleForRole(target, "orchestrator"), RequestEligible: routeTargetEligibleForRole(target, "orchestrator"), ToolCapable: true}
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}

func nullIfEmpty(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

func lastUserExcerpt(req *Request) string {
	if req == nil {
		return ""
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return req.Messages[i].Content
		}
	}
	return ""
}

// resolveRouteTargetTier returns the routing tier for a model, preferring what the operator DECLARED
// over what its name suggests.
//
// THE DEFECT THIS CLOSES (#248): tier was inferred from name substrings alone, and a substring table
// cannot know a model it has never seen. Measured on the models actually installed here:
// Qwen2.5-7B-Instruct reads as Small, and Qwen3-30B-A3B (the pinned local primary) reads as Large on
// its 30B TOTAL parameters even though only ~3B are active and it measurably outruns the 7B.
//
// An empty declaration changes nothing, so this is additive: a config that declares no tier keeps the
// exact behaviour it had. An UNPARSEABLE declaration also falls through to the guess rather than
// failing the route -- validation rejects a bad value at config load, so reaching here with one means
// the value arrived from somewhere validation does not cover, and refusing to route a model over a
// malformed label would turn a cosmetic mistake into an outage.
func resolveRouteTargetTier(model string, policy ModelPolicy) ModelTier {
	if tier, ok := ParseModelTier(policy.Tier); ok {
		return tier
	}
	return inferRouteTargetTier(model)
}

// ParseModelTier maps a declared tier name to its ModelTier, reporting ok=false for anything else
// (including the empty string, which means "not declared").
func ParseModelTier(name string) (ModelTier, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "small":
		return TierSmall, true
	case "medium":
		return TierMedium, true
	case "large":
		return TierLarge, true
	case "frontier":
		return TierFrontier, true
	}
	return TierSmall, false
}

// ValidModelTierNames are the accepted declared-tier values, for validation and operator messages.
func ValidModelTierNames() []string { return []string{"small", "medium", "large", "frontier"} }

func inferRouteTargetTier(model string) ModelTier {
	lower := strings.ToLower(model)

	if strings.Contains(lower, "mini") || strings.Contains(lower, "small") {
		return TierSmall
	}
	if strings.Contains(lower, "turbo") || strings.Contains(lower, "preview") || strings.Contains(lower, "frontier") {
		return TierFrontier
	}

	// Handle MoE-style sizes such as 8x7b.
	if size := extractMoEParameterCount(lower); size > 0 {
		return tierForParameterCount(size)
	}

	var size int
	if _, err := fmt.Sscanf(extractModelSizeToken(lower), "%d", &size); err == nil && size > 0 {
		return tierForParameterCount(size)
	}

	switch {
	case strings.Contains(lower, "gemma4"), strings.Contains(lower, "gpt-4"), strings.Contains(lower, "kimi-k2"):
		return TierLarge
	default:
		return TierMedium
	}
}

func extractModelSizeToken(model string) string {
	for i := 0; i < len(model); i++ {
		if model[i] < '0' || model[i] > '9' {
			continue
		}
		j := i
		for j < len(model) && model[j] >= '0' && model[j] <= '9' {
			j++
		}
		if j < len(model) && model[j] == 'b' {
			return model[i:j]
		}
	}
	return ""
}

func extractMoEParameterCount(model string) int {
	for i := 0; i < len(model); i++ {
		if model[i] < '0' || model[i] > '9' {
			continue
		}
		j := i
		for j < len(model) && model[j] >= '0' && model[j] <= '9' {
			j++
		}
		if j >= len(model) || model[j] != 'x' {
			continue
		}
		k := j + 1
		for k < len(model) && model[k] >= '0' && model[k] <= '9' {
			k++
		}
		if k >= len(model) || model[k] != 'b' {
			continue
		}

		var lhs, rhs int
		if _, err := fmt.Sscanf(model[i:j], "%d", &lhs); err != nil {
			continue
		}
		if _, err := fmt.Sscanf(model[j+1:k], "%d", &rhs); err != nil {
			continue
		}
		return lhs * rhs
	}
	return 0
}

func tierForParameterCount(size int) ModelTier {
	switch {
	case size <= 8:
		return TierSmall
	case size <= 16:
		return TierMedium
	case size <= 40:
		return TierLarge
	default:
		return TierFrontier
	}
}
