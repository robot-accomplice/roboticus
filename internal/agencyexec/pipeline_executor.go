package agencyexec

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/core"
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
	// Autonomous-spend cost guard (educate, don't forbid): when this autonomous turn
	// would route cloud but the cloud token budget is exhausted (or zero), DEGRADE it
	// to the free local route instead of hard-blocking it. No cloud burn, no forbid —
	// the turn still runs, just locally. Raise agency.cloud_token_daily_limit to allow
	// agency cloud spend.
	preferLocal := e.AgencyConfig.PreferLocalModel
	if e.CloudModelRoute && e.AgencyConfig.CloudTokenDailyLimit <= 0 {
		log.Info().Msg("agency: cloud token budget is zero — running this autonomous turn on the free local route instead of paid cloud (raise agency.cloud_token_daily_limit to allow agency cloud)")
		preferLocal = true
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
	b.WriteString("Execute only the bounded task below through the normal pipeline, tool, guard, verifier, telemetry, and finalization paths.\n")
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
