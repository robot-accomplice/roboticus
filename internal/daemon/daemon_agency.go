package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agency"
	"kopos/internal/agencyexec"
	"kopos/internal/api"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/pipeline"
)

func (d *Daemon) startAgencyEvaluationLoop(ctx context.Context) {
	d.agencyLoopMu.Lock()
	defer d.agencyLoopMu.Unlock()
	d.startAgencyEvaluationLoopLocked(ctx)
}

func (d *Daemon) startAgencyEvaluationLoopLocked(ctx context.Context) {
	// Refuse to register a new worker once shutdown has begun: Stop() has (or is
	// about to) call wg.Wait(), and a wg.Add after Wait panics. Checked under
	// agencyLoopMu (held by callers); Stop sets stopping then takes an
	// agencyLoopMu barrier before Wait, so this load can't miss the store.
	if d.stopping.Load() {
		return
	}
	if !d.agencyEvaluationEnabled() {
		return
	}
	if d.agencyLoopCancel != nil {
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	d.agencyLoopID++
	loopID := d.agencyLoopID
	triggerCh := make(chan struct{}, 1)
	d.agencyLoopCancel = cancel
	d.agencyTriggerCh = triggerCh
	interval := d.agencyCadenceInterval()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() {
			d.agencyLoopMu.Lock()
			if d.agencyLoopID == loopID {
				d.agencyLoopCancel = nil
				d.agencyTriggerCh = nil
			}
			d.agencyLoopMu.Unlock()
		}()
		d.runAgencyEvaluation(loopCtx)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				d.runAgencyEvaluation(loopCtx)
			case <-triggerCh:
				d.runPostDreamingAgencyEvaluation(loopCtx)
			case <-loopCtx.Done():
				return
			}
		}
	}()
}

func (d *Daemon) currentConfig() *core.Config {
	if d == nil {
		return nil
	}
	if d.cfgHolder != nil {
		return d.cfgHolder.Current()
	}
	if cur := d.fallbackCfg.Current(); cur != nil {
		return cur
	}
	return d.cfg
}

func (d *Daemon) applyAgencyRuntimeConfig(ctx context.Context, cfg core.AgencyConfig) (map[string]any, error) {
	cur := d.currentConfig()
	if d == nil || cur == nil || d.store == nil {
		return nil, errors.New("daemon agency runtime is unavailable")
	}
	d.agencyLoopMu.Lock()
	defer d.agencyLoopMu.Unlock()

	cur = d.currentConfig()
	if cur == nil {
		return nil, errors.New("daemon agency runtime is unavailable")
	}
	next := *cur
	next.Agency = cfg
	if d.cfgHolder != nil {
		d.cfgHolder.Store(&next)
	} else {
		d.fallbackCfg.Store(&next)
	}
	d.agencySvc = newAgencyService(&next, d.store, d.embedClient, d.vaultScan)
	if d.llm != nil {
		d.llm.SetAgencyCloudBudget(llm.AgencyCloudBudgetFromConfig(cfg))
	}
	if d.agencyLoopCancel != nil {
		d.agencyLoopCancel()
		d.agencyLoopCancel = nil
		d.agencyLoopID++
	}

	loopActive := false
	if d.agencyEvaluationEnabled() {
		loopCtx := d.runtimeCtx
		if loopCtx == nil {
			loopCtx = ctx
		}
		if loopCtx == nil {
			loopCtx = context.Background()
		}
		d.startAgencyEvaluationLoopLocked(loopCtx)
		loopActive = d.agencyLoopCancel != nil
	}
	if d.eventBus != nil {
		d.eventBus.NotifyTopicChanged(api.TopicAgency)
	}
	log.Info().
		Bool("enabled", cfg.Enabled).
		Str("agency_level", cfg.AgencyLevel).
		Str("autonomy_level", cfg.AutonomyLevel).
		Int("cadence_minutes", cfg.CadenceMinutes).
		Bool("loop_active", loopActive).
		Msg("agency runtime config applied")
	return map[string]any{
		"status":           "applied",
		"restart_required": false,
		"loop_active":      loopActive,
		"cadence_minutes":  cfg.CadenceMinutes,
	}, nil
}

func (d *Daemon) agencyEvaluationEnabled() bool {
	cfg := d.currentConfig()
	return d != nil && cfg != nil && cfg.Agency.Enabled && !cfg.Agency.Paused && d.agencySvc != nil
}

func (d *Daemon) agencyCadenceInterval() time.Duration {
	cfg := d.currentConfig()
	if d == nil || cfg == nil || cfg.Agency.CadenceMinutes <= 0 {
		return time.Hour
	}
	return time.Duration(cfg.Agency.CadenceMinutes) * time.Minute
}

func (d *Daemon) agencyExecutionLimit() int {
	cfg := d.currentConfig()
	if d == nil || cfg == nil || cfg.Agency.MaxConcurrentTasks < 1 {
		return 1
	}
	return cfg.Agency.MaxConcurrentTasks
}

func (d *Daemon) runAgencyEvaluation(ctx context.Context) {
	if deferred, reason := d.backgroundInferenceDeferred(ctx); deferred {
		log.Debug().Str("reason", reason).Msg("agency evaluation deferred")
		return
	}
	// Background autonomous-evaluation writer: yields the serialized writer to startup
	// and the inference path so agency decisions never stall a turn (per-subsystem fairness).
	ctx = core.WithDBWriter(ctx, core.DBWriterAgency)
	d.agencyLoopMu.Lock()
	svc := d.agencySvc
	d.agencyLoopMu.Unlock()
	if svc == nil {
		log.Warn().Msg("agency evaluation skipped: agency service unavailable")
		return
	}
	results, err := svc.Evaluate(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("agency evaluation failed")
		return
	}
	counts := map[string]int{}
	executionLimit := d.agencyExecutionLimit()
	executionAttempts := 0
	deferredCapacity := 0
	for _, result := range results {
		counts[result.Decision.Disposition]++
		if result.Outcome == agency.OutcomeParked {
			// One operator notification per parking event; the service skips
			// parked candidates silently until the retry horizon passes.
			d.publishAgencyOutcome(result, agency.OutcomeParked, result.Decision.Reason)
			continue
		}
		if result.Decision.Disposition == agency.DispositionExecuteAllowed {
			if executionAttempts >= executionLimit {
				deferredCapacity++
				d.updateAgencyDecisionOutcome(ctx, result.AuditID, "execution_deferred_capacity")
				continue
			}
			executionAttempts++
			d.executeAgencyDecision(ctx, result)
		}
	}
	d.surfaceStandingBlocks(results)
	d.sendAgencyOutreach(ctx, results)
	d.requestAgencyGrants(ctx, time.Now())
	log.Info().
		Int("candidates", len(results)).
		Int("execute_allowed", counts["execute_allowed"]).
		Int("execution_attempted", executionAttempts).
		Int("execution_deferred_capacity", deferredCapacity).
		Int("execution_limit", executionLimit).
		Int("requires_confirmation", counts["requires_confirmation"]).
		Int("propose_only", counts["propose_only"]).
		Int("blocked", counts["blocked"]).
		Msg("agency evaluation completed")
	if d.eventBus != nil {
		d.eventBus.NotifyTopicChanged(api.TopicAgency)
	}
}

// agencyRegateRefusedOutcome marks a decision that admitted execution when it
// was made but no longer does under the CURRENT config at the execute boundary
// (D3 payoff / defense-in-depth). The decision is NOT run.
//
// Accounting decision: this outcome is deliberately NOT counted by
// ExecutedAttemptCount (db agency_repo.go counts only 'executed' and
// 'execution_failed') and is NOT swept by repairAgencyChurnArtifacts. A re-gate
// refusal is a config-tightening event, not a candidate fault — the candidate
// never ran and nothing was billed, so it must not consume the candidate's park
// budget. If it did, an operator briefly tightening then relaxing policy could
// silently park otherwise-healthy candidates.
const agencyRegateRefusedOutcome = "execution_refused_regate"

// agencyDecisionStillAdmitsExecution re-derives, against the CURRENT agency
// config, whether a previously execute_allowed decision still admits execution.
// It reuses Policy.Classify over the candidate reconstructed from the decision's
// persisted basis (agencyCandidateFromDecision) rather than duplicating gate
// logic, so any tightening (autonomy lowered, scope/class removed, sensitivity
// now gated, agency disabled) flips the result to refuse. The reconstructed
// candidate has no Risk field (basis does not persist it); that only affects the
// unknown-risk propose_only branch, which can never widen execution, so re-gate
// stays strictly no-more-permissive than the original decision.
func agencyDecisionStillAdmitsExecution(cfg core.AgencyConfig, bounds []core.AgencyBound, decision agency.Decision) bool {
	regate := agency.NewPolicy(cfg).ClassifyWithBounds(agencyCandidateFromDecision(decision), bounds)
	return regate.Disposition == agency.DispositionExecuteAllowed
}

func (d *Daemon) executeAgencyDecision(ctx context.Context, result agency.EvaluationResult) {
	var bounds []core.AgencyBound
	if d != nil && d.store != nil {
		loaded, err := db.NewAgencyBoundsRepository(d.store).ListBounds(ctx)
		if err != nil {
			log.Warn().Err(err).Str("candidate_id", result.Decision.CandidateID).Msg("agency execution refused: bounds unreadable at re-gate")
			d.updateAgencyDecisionOutcome(ctx, result.AuditID, agencyRegateRefusedOutcome)
			d.publishAgencyOutcome(result, agencyRegateRefusedOutcome, "agency bounds could not be read: "+err.Error())
			return
		}
		bounds = loaded
	}
	if cur := d.currentConfig(); cur != nil && !agencyDecisionStillAdmitsExecution(cur.Agency, bounds, result.Decision) {
		log.Warn().
			Str("candidate_id", result.Decision.CandidateID).
			Str("scope", result.Decision.Scope).
			Str("action_class", result.Decision.ActionClass).
			Msg("agency execution refused: current config no longer admits this decision (re-gate)")
		d.updateAgencyDecisionOutcome(ctx, result.AuditID, agencyRegateRefusedOutcome)
		d.publishAgencyOutcome(result, agencyRegateRefusedOutcome, "current agency config no longer admits this decision")
		return
	}
	d.runAgencyDecision(ctx, result)
}

// runAgencyDecision runs a decision that has passed its gate: the re-gate of an execute_allowed
// decision, or the confirmed re-check of a decision the principal confirmed.
func (d *Daemon) runAgencyDecision(ctx context.Context, result agency.EvaluationResult) {

	runner := d.agencyExecutionRunner()
	if runner == nil {
		log.Warn().
			Str("candidate_id", result.Decision.CandidateID).
			Msg("agency execution skipped: pipeline runner unavailable")
		outcome := "execution_skipped_no_runner"
		d.updateAgencyDecisionOutcome(ctx, result.AuditID, outcome)
		d.publishAgencyOutcome(result, outcome, "pipeline runner unavailable")
		return
	}

	var agencyCfg core.AgencyConfig
	if cur := d.currentConfig(); cur != nil {
		agencyCfg = cur.Agency
	}
	executor := agencyexec.PipelineExecutor{
		Runner:          runner,
		AgentID:         "agency",
		AgentName:       d.agencyAgentName(),
		AgencyConfig:    agencyCfg,
		CloudModelRoute: d.agencyPrimaryRouteUsesCloud(),
	}
	_, err := executor.Execute(ctx, agencyCandidateFromDecision(result.Decision), result.Decision)
	if err != nil {
		if errors.Is(err, llm.ErrAgencyCloudBudgetExceeded) {
			log.Warn().
				Err(err).
				Str("candidate_id", result.Decision.CandidateID).
				Str("scope", result.Decision.Scope).
				Str("action_class", result.Decision.ActionClass).
				Msg("agency execution refused by paid-cloud spend guard")
			d.updateAgencyDecisionOutcome(context.WithoutCancel(ctx), result.AuditID, agencyBudgetPausedOutcome)
			d.publishAgencyOutcome(result, agencyBudgetPausedOutcome, err.Error())
			return
		}
		log.Warn().
			Err(err).
			Str("candidate_id", result.Decision.CandidateID).
			Str("scope", result.Decision.Scope).
			Str("action_class", result.Decision.ActionClass).
			Msg("agency execution failed")
		outcome := "execution_failed"
		d.updateAgencyDecisionOutcome(ctx, result.AuditID, outcome)
		d.publishAgencyOutcome(result, outcome, err.Error())
		return
	}
	outcome := "executed"
	d.updateAgencyDecisionOutcome(ctx, result.AuditID, outcome)
	d.publishAgencyOutcome(result, outcome, "")
}

// agencyStandingBlockOutcome is the outcome label for a recurring agency block
// that has crossed the standing-block threshold. It rides the same operator
// notification seam as other agency outcomes so notification_policy gating and
// the dashboard event topic apply uniformly.
const agencyStandingBlockOutcome = "standing_block"

// surfaceStandingBlocks feeds this cycle's blocked decisions to the in-memory
// streak tracker and emits ONE operator notification per candidate whose block
// just became standing (blocked for standingBlockThreshold consecutive cycles).
// This closes the silent-suppression gap where a recurring blocked proposal —
// e.g. a starved scheduler catch-up rejected every cadence with "candidate
// action class is not allowed" — never reached the operator despite
// notification_policy=every_action. The tracker dedupes: a key stays silent
// after notifying until its block clears and recurs.
func (d *Daemon) surfaceStandingBlocks(results []agency.EvaluationResult) {
	if d == nil || d.standingBlockState == nil {
		return
	}
	decisions := make([]agency.Decision, 0, len(results))
	byKey := make(map[agency.StandingBlockKey]agency.Decision, len(results))
	for _, result := range results {
		decisions = append(decisions, result.Decision)
		if result.Decision.Disposition == agency.DispositionBlocked {
			byKey[agency.StandingBlockKeyForDecision(result.Decision)] = result.Decision
		}
	}

	d.agencyLoopMu.Lock()
	crossed := d.standingBlockState.RecordCycle(decisions)
	d.agencyLoopMu.Unlock()

	for _, key := range crossed {
		decision := byKey[key]
		log.Warn().
			Str("candidate_id", decision.CandidateID).
			Str("scope", decision.Scope).
			Str("action_class", decision.ActionClass).
			Str("reason", decision.Reason).
			Int("threshold_cycles", agency.StandingBlockThreshold).
			Msg("agency proposal blocked for consecutive cycles; surfacing standing block to operator")
		d.publishAgencyOutcome(
			agency.EvaluationResult{Decision: decision},
			agencyStandingBlockOutcome,
			decision.Reason,
		)
	}
}

func (d *Daemon) publishAgencyOutcome(result agency.EvaluationResult, outcome, detail string) {
	cfg := d.currentConfig()
	if d == nil || cfg == nil || d.eventBus == nil || cfg.Agency.NotificationPolicy == core.AgencyNotificationSilentAudit {
		return
	}
	payload := map[string]any{
		"audit_id":      result.AuditID,
		"candidate_id":  result.Decision.CandidateID,
		"summary":       result.Decision.Summary,
		"scope":         result.Decision.Scope,
		"action_class":  result.Decision.ActionClass,
		"disposition":   result.Decision.Disposition,
		"outcome":       outcome,
		"detail":        detail,
		"policy":        cfg.Agency.NotificationPolicy,
		"origin":        "runtime",
		"operator_text": agencyOutcomeOperatorText(result.Decision, outcome, detail),
	}
	d.eventBus.PublishEvent("agency.outcome", payload)
	d.eventBus.NotifyTopicChanged(api.TopicAgency)
}

func agencyOutcomeOperatorText(decision agency.Decision, outcome, detail string) string {
	summary := strings.TrimSpace(decision.Summary)
	if summary == "" {
		summary = strings.TrimSpace(decision.CandidateID)
	}
	switch outcome {
	case "executed":
		return fmt.Sprintf("Agency action completed: %s", summary)
	case agency.OutcomeParked:
		if strings.TrimSpace(detail) != "" {
			return fmt.Sprintf("Agency parked an item that isn't making progress: %s (%s)", summary, strings.TrimSpace(detail))
		}
		return fmt.Sprintf("Agency parked an item that isn't making progress: %s", summary)
	case "execution_failed":
		if strings.TrimSpace(detail) == "" {
			return fmt.Sprintf("Agency action failed: %s", summary)
		}
		return fmt.Sprintf("Agency action failed: %s (%s)", summary, strings.TrimSpace(detail))
	case "execution_skipped_no_runner":
		return fmt.Sprintf("Agency action was not executed because the runtime pipeline runner is unavailable: %s", summary)
	case agencyRegateRefusedOutcome:
		return fmt.Sprintf("Agency action was refused because the current policy no longer admits it: %s", summary)
	case agencyBudgetPausedOutcome:
		if strings.TrimSpace(detail) != "" {
			return fmt.Sprintf("Agency paused by cloud spend guard: %s (%s)", summary, strings.TrimSpace(detail))
		}
		return fmt.Sprintf("Agency paused by cloud spend guard: %s", summary)
	case agencyStandingBlockOutcome:
		if strings.TrimSpace(detail) != "" {
			return fmt.Sprintf("Agency proposal has been blocked for %d straight cycles and isn't recovering: %s (%s)", agency.StandingBlockThreshold, summary, strings.TrimSpace(detail))
		}
		return fmt.Sprintf("Agency proposal has been blocked for %d straight cycles and isn't recovering: %s", agency.StandingBlockThreshold, summary)
	default:
		if strings.TrimSpace(detail) == "" {
			return fmt.Sprintf("Agency action outcome %s: %s", outcome, summary)
		}
		return fmt.Sprintf("Agency action outcome %s: %s (%s)", outcome, summary, strings.TrimSpace(detail))
	}
}

func (d *Daemon) agencyExecutionRunner() pipeline.Runner {
	if d == nil {
		return nil
	}
	if d.agencyRunner != nil {
		return d.agencyRunner
	}
	if d.pipe != nil {
		return d.pipe
	}
	return nil
}

func (d *Daemon) agencyAgentName() string {
	cfg := d.currentConfig()
	if cfg == nil || strings.TrimSpace(cfg.Agent.Name) == "" {
		return "Kopos"
	}
	return strings.TrimSpace(cfg.Agent.Name)
}

func (d *Daemon) agencyPrimaryRouteUsesCloud() bool {
	cfg := d.currentConfig()
	if cfg == nil {
		return false
	}
	providerName, _, ok := strings.Cut(strings.TrimSpace(cfg.Models.Primary), "/")
	if !ok {
		return false
	}
	provider, ok := cfg.Providers[providerName]
	return ok && !provider.IsLocal
}

func (d *Daemon) updateAgencyDecisionOutcome(ctx context.Context, auditID, outcome string) {
	if d == nil || d.store == nil || strings.TrimSpace(auditID) == "" {
		return
	}
	if err := db.NewAgencyRepository(d.store).UpdateDecisionOutcome(ctx, auditID, outcome); err != nil {
		log.Warn().Err(err).Str("agency_audit_id", auditID).Str("outcome", outcome).Msg("agency decision outcome update failed")
	}
}

func agencyCandidateFromDecision(decision agency.Decision) agency.CandidateAction {
	flags := decision.Basis.Flags
	return agency.CandidateAction{
		ID:                  decision.CandidateID,
		Summary:             decision.Summary,
		Scope:               decision.Scope,
		ActionClass:         decision.ActionClass,
		EvidenceRefs:        append([]string(nil), decision.EvidenceRefs...),
		RequiresWrite:       flags.RequiresWrite,
		ExternalEffect:      flags.ExternalEffect,
		Destructive:         flags.Destructive,
		CredentialSensitive: flags.CredentialSensitive,
		Financial:           flags.Financial,
		PrivacySensitive:    flags.PrivacySensitive,
	}
}
