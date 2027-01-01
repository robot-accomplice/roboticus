package routingview

import (
	"context"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

func ReadDiagnostics(ctx context.Context, store *db.Store, cfg *core.Config, _ *llm.Service) map[string]any {
	if cfg == nil {
		cfg = &core.Config{}
	}
	specs := make([]string, 0, 1+len(cfg.Models.Fallback))
	if strings.TrimSpace(cfg.Models.Primary) != "" {
		specs = append(specs, cfg.Models.Primary)
	}
	specs = append(specs, cfg.Models.Fallback...)
	policies := llm.EffectiveModelPolicies(ctx, store, cfg.Models.Policy)
	persistedPolicy := []db.ModelPolicyRow{}
	if store != nil {
		persistedPolicy = db.ListModelPolicies(ctx, store)
	}
	overrides := make(map[string]llm.RoleEligibility, len(cfg.Models.RoleEligibility))
	for model, eligibility := range cfg.Models.RoleEligibility {
		overrides[model] = llm.RoleEligibility{
			Orchestrator: eligibility.Orchestrator,
			Subagent:     eligibility.Subagent,
			Reason:       eligibility.Reason,
		}
	}
	// The DB row is the routing profile's only home (KOP-437); nil means the defaults apply.
	var profile *llm.RoutingProfile
	if w, ok := llm.LoadRoutingProfile(ctx, store); ok {
		p := llm.RoutingProfileOf(w)
		profile = &p
	}
	return map[string]any{
		"config": map[string]any{
			"routing_mode":      cfg.Models.Routing.Mode,
			"primary":           cfg.Models.Primary,
			"fallbacks":         cfg.Models.Fallback,
			"policy":            cfg.Models.Policy,
			"persisted_policy":  persistedPolicy,
			"cost_aware":        cfg.Models.Routing.CostAware,
			"cost_weight":       cfg.Models.Routing.CostWeight,
			"profile":           profile,
			"role_eligibility":  cfg.Models.RoleEligibility,
			"effective_policy":  llm.EffectiveModelPolicy(specs, policies),
			"effective_targets": llm.EffectiveRoleEligibility(specs, overrides),
		},
	}
}
