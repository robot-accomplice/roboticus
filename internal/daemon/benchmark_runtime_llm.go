package daemon

import (
	"context"
	"fmt"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
)

// newBenchmarkLLMService constructs the LLM service for the benchmark runtime
// from the resolved provider list and routing config.
func newBenchmarkLLMService(ctx context.Context, cfg *core.Config, store *db.Store, providers []llm.Provider, resolveKey llm.KeyResolverFunc, bgWorker *core.BackgroundWorker, errBus *errbus.ErrorBus) (*llm.Service, error) {
	llmSvc, err := llm.NewService(llm.ServiceConfig{
		// The service resolves keys through the keystore it was HANDED, rather than whatever was
		// last installed process-wide (KOP-120 (#354)).
		KeyResolver: resolveKey,
		Providers:   providers,
		Primary:     cfg.Models.Primary,
		Fallbacks:   cfg.Models.Fallback,
		// Every service in the process spends against the SAME daily total, so each one carries
		// the ceiling. Auxiliary services have no operator channel, so they refuse rather than ask.
		DailyInferenceBudget: cfg.Treasury.DailyInferenceBudget,
		// The MEASURED window of every route served by the bundled chat host. It is what the
		// dispatch guard refuses an oversized request against (KOP-201).
		BundledChatCtxSize: resolveChatTuning(cfg).CtxSize,
		Policies:           llm.EffectiveModelPolicies(ctx, store, cfg.Models.Policy),
		Router: llm.RouterConfig{
			CostAware:             cfg.Models.Routing.CostAware,
			LocalFirst:            cfg.Models.Routing.LocalFirst,
			AccuracyFloor:         cfg.Models.Routing.AccuracyFloor,
			AccuracyMinObs:        cfg.Models.Routing.AccuracyMinObs,
			PerProviderTimeoutSec: cfg.Models.Routing.PerProviderTimeoutSecs,
			LatencyBudgetFraction: cfg.Models.Routing.LatencyBudgetFraction,
		},
		RoleEligibility: func() map[string]llm.RoleEligibility {
			out := make(map[string]llm.RoleEligibility, len(cfg.Models.RoleEligibility))
			for model, eligibility := range cfg.Models.RoleEligibility {
				out[model] = llm.RoleEligibility{
					Orchestrator: eligibility.Orchestrator,
					Subagent:     eligibility.Subagent,
					Reason:       eligibility.Reason,
				}
			}
			return out
		}(),
		BGWorker:      bgWorker,
		ErrBus:        errBus,
		ToolBlocklist: cfg.Models.ToolBlocklist,
		ToolAllowlist: cfg.Models.ToolAllowlist,
		Multimodal:    cfg.Multimodal,
	}, store)
	if err != nil {
		return nil, fmt.Errorf("benchmark runtime: init LLM: %w", err)
	}
	return llmSvc, nil
}
