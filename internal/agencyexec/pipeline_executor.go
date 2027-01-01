package agencyexec

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

// PipelineExecutor is the canonical execution adapter for approved autonomous
// work. It turns a policy-approved candidate into an ordinary pipeline turn
// instead of letting scheduler, dashboard, or connector code execute business
// logic directly.
type PipelineExecutor struct {
	Runner          pipeline.Runner
	AgentID         string
	AgentName       string
	AgencyConfig    core.AgencyConfig
	CloudModelRoute bool
}

func (e PipelineExecutor) Execute(ctx context.Context, candidate agency.CandidateAction, decision agency.Decision) (*pipeline.Outcome, error) {
	if e.Runner == nil {
		return nil, errors.New("agency pipeline executor requires a runner")
	}
	if decision.Disposition != agency.DispositionExecuteAllowed {
		return nil, fmt.Errorf("agency candidate disposition %q is not executable", decision.Disposition)
	}
	// Attribute all inference calls inside this turn to "agency" so the paid-cloud
	// spend guard and background budget share can measure and cap them (KOP-50).
	ctx = llm.WithCostSource(ctx, llm.CostSourceAgency, candidate.ID)
	maxTurns := e.AgencyConfig.EffectiveMaxExecutionTurns()
	if agency.IsReadOnlyActionClass(decision.ActionClass) {
		if roMax := e.AgencyConfig.EffectiveReadOnlyMaxTurns(); roMax > 0 && (maxTurns == 0 || roMax < maxTurns) {
			maxTurns = roMax
		}
		if e.AgencyConfig.ReadOnlyNoReasoning {
			ctx = core.WithForceNoReasoning(ctx)
		}
	}
	if maxTurns > 0 {
		ctx = core.WithMaxReactTurns(ctx, maxTurns)
	}

	// Autonomous-spend cost guard (educate, don't forbid): when both paid-cloud caps
	// are 0 (default), degrade this autonomous turn to the free local route AND forbid
	// cloud fallback via llm.WithLocalOnly so a local failure never silently bills cloud.
	preferLocal := e.AgencyConfig.PreferLocalModel
	if e.AgencyConfig.CloudTokenDailyLimit <= 0 && e.AgencyConfig.CloudCostDailyLimit <= 0 {
		if e.CloudModelRoute {
			log.Info().Msg("agency: cloud token and cost budgets are zero, running this autonomous turn local-only with no cloud fallback (raise agency.cloud_token_daily_limit or agency.cloud_cost_daily_limit to allow agency cloud)")
		}
		preferLocal = true
		ctx = llm.WithLocalOnly(ctx)
	}
	content := agencyPipelinePrompt(candidate, decision)
	cfg := pipeline.PresetCron()
	cfg.ChannelLabel = "agency"
	return pipeline.RunPipeline(ctx, e.Runner, cfg, pipeline.Input{
		Content:   content,
		AgentID:   e.AgentID,
		AgentName: e.AgentName,
		Platform:  "agency",
		SenderID:  "agency",
		ChatID:    "agency",
		// Confine read-only action classes (observe/summarize/diagnose) to a
		// read-only tool surface: the policy approved a read-only intent, so
		// execution must not reach state-changing tools.
		ReadOnlyToolSurface: agency.IsReadOnlyActionClass(decision.ActionClass),
		// Autonomous turn: an honest capability denial must complete the task,
		// not be retried into exhaustion by the capability-denial false-denial.
		Autonomous: true,
		// Route this agency turn to a local model (free) when configured, with
		// cloud fallback — the autonomous cost control. Honored only because this
		// turn is Autonomous; it cannot affect interactive turns.
		PreferLocalModel: preferLocal,
	})
}

func agencyPipelinePrompt(candidate agency.CandidateAction, decision agency.Decision) string {
	var b strings.Builder
	b.WriteString("Autonomous agency action approved by runtime policy.\n")
	b.WriteString("Execute only the bounded task below through the normal pipeline, tool, guard, telemetry, and finalization paths.\n")
	b.WriteString("If execution is blocked, report the concrete blocker instead of inventing completion.\n\n")
	fmt.Fprintf(&b, "Candidate: %s\n", strings.TrimSpace(candidate.Summary))
	fmt.Fprintf(&b, "Scope: %s\n", strings.TrimSpace(candidate.Scope))
	fmt.Fprintf(&b, "Action class: %s\n", strings.TrimSpace(candidate.ActionClass))
	fmt.Fprintf(&b, "Policy disposition: %s\n", decision.Disposition)
	fmt.Fprintf(&b, "Policy reason: %s\n", strings.TrimSpace(decision.Reason))
	if len(candidate.EvidenceRefs) > 0 {
		b.WriteString("Evidence refs:\n")
		for _, ref := range candidate.EvidenceRefs {
			ref = strings.TrimSpace(ref)
			if ref != "" {
				fmt.Fprintf(&b, "- %s\n", ref)
			}
		}
	}
	return b.String()
}
