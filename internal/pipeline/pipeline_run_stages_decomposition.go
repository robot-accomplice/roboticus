// Code organization: part of package pipeline, split from pipeline_run_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"strings"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/artifacts"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/inflight"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/pipeline/turntext"
	"roboticus/internal/textutil"

	"github.com/rs/zerolog/log"
)

// ── Stage 7: Decomposition gate + 7.5 task synthesis ──────────────────

func (p *Pipeline) stageDecomposition(ctx context.Context, pc *pipelineContext) {
	pc.tr.BeginStage(trace.StageDecompositionGate)
	p.inflight.Tasks.Start(pc.taskID, pc.msgID)
	var verificationSubgoalsHint []string
	if pc.cfg.DecompositionGate {
		d := EvaluateDecomposition(pc.operatorText(), len(pc.session.Messages()))
		pc.decomp = &d
		verificationSubgoalsHint = append(verificationSubgoalsHint, d.Subtasks...)
		p.inflight.Tasks.Classify(pc.taskID, inflight.TaskClassification(pc.decomp.Decision))
		pc.tr.Annotate("decision", pc.decomp.Decision.String())
		if pc.decomp.Decision == DecompDelegated && len(pc.decomp.Subtasks) > 0 {
			pc.tr.Annotate("subtask_count", len(pc.decomp.Subtasks))
			p.inflight.Tasks.Delegate(pc.taskID, pc.input.AgentID, nil)
			log.Debug().
				Str("task", pc.taskID).
				Str("session", pc.session.ID).
				Str("agent", pc.input.AgentID).
				Int("subtasks", len(pc.decomp.Subtasks)).
				Msg("task delegated via decomposition gate")
		}
	} else {
		pc.decomp = &DecompositionResult{Decision: DecompCentralized}
	}
	pc.tr.EndSpan("ok")

	// Stage 7.5: Task state synthesis (Rust: synthesize_task_state + plan).
	//
	// Turn-envelope policy is safety/control-plane routing, not optional
	// product polish. It must run even when the experimental task operating
	// state feature flag is disabled, otherwise context-setting turns can be
	// exposed to mutating tools before guards ever get a chance to classify the
	// speech act.
	pc.tr.BeginStage(trace.StageTaskSynthesis)
	// Populate capability-bearing enabled skill lexicon from the same
	// authoritative inventory the operator sees. Capability fit must not
	// rely on whitespace-splitting raw skill names alone.
	var agentSkills []string
	if p.store != nil {
		agentSkills = SkillCapabilityLexiconFromDB(p.store)
	}
	agentSkills = append(agentSkills, RuntimeCapabilityLexiconFromPruner(p.pruner)...)
	// Classify the turn once (single embed) and record the margins on the
	// session: intent synthesis (fallthrough rescue), policy-content derivation
	// (semantic topic-shift breaking live-info inheritance), and the
	// force-tool-call decision below all consume the same classification.
	turnCl := p.classifiers.Turn.Classify(ctx, pc.content)
	pc.session.SetTurnClassificationMargins(turnCl.RequiresToolMargin, turnCl.TopicShiftMargin)
	pc.session.SetTurnLeansInspection(turnCl.LeansInspection())
	pc.session.SetTurnLeansLiveWeb(turnCl.LeansLiveWeb())
	pc.session.SetTurnLeansPriorContext(turnCl.LeansPriorContext())
	if turnCl.Classified && p.store != nil && pc.msgID != "" {
		if err := db.SetSessionMessageLiveWeb(ctx, p.store, pc.msgID, turnCl.LeansLiveWeb()); err != nil {
			log.Debug().Err(err).Str("msg", pc.msgID).Msg("failed to persist live-web classification on user message")
		}
	}
	pc.synthesis = tasksynth.SynthesizeTaskStateClassified(pc.content, pc.session.TurnCount(), agentSkills, turnCl)
	// User-intent sovereignty: when the turn semantically expresses a delegation COMMAND,
	// plan delegation. Delegation is normally the orchestrator's own call (the synthesis
	// heuristic above), but an explicit or semantic user request to use a subagent overrides
	// the default execute-directly plan — the agent must not silently do the work itself when
	// told to hand it off. The embedding classifier (not a keyword) separates a delegation
	// command from a query ABOUT subagents, so "what can your subagents do" is unaffected.
	if p.classifiers.Intent != nil && pc.synthesis.PlannedAction == "execute_directly" && !pc.session.ReadOnlyToolSurface() {
		if intent, conf := p.classifiers.Intent.Classify(ctx, pc.content); intent == classify.IntentDelegation && conf > 0 {
			pc.synthesis.PlannedAction = "delegate_to_specialist"
		}
	}
	// Resolve the inherited live-web turn ONCE, here, where ctx and the classifier are both
	// in hand. The three consumer sites then embed nothing. Set unconditionally, empty string
	// included, so a value never carries over from the previous turn.
	priorLiveWeb := ""
	if shouldInheritPriorLiveWeb(pc.content, pc.session) {
		priorLiveWeb = resolvePriorLiveWebTurnWithStore(
			ctx, p.store, pc.session.ID, pc.msgID,
			func(turn string) bool { return p.classifiers.Turn.Classify(ctx, turn).LeansLiveWeb() },
			pc.content, pc.session.Messages())
	}
	pc.session.SetPriorLiveWebTurn(priorLiveWeb)
	policyContent := EffectiveTurnPolicyContent(pc.content, pc.session)
	percept := perception.BuildPerceptionClassified(policyContent, pc.synthesis, turnCl)
	pc.policy = turnpolicy.DeriveTurnEnvelopePolicyClassified(policyContent, pc.synthesis, percept, pc.session.TurnCount(), turnCl, p.currentSettings().TurnEnvelopes)
	pc.session.SetTurnEnvelopePolicy(string(pc.policy.Weight), string(pc.policy.ToolProfile), pc.policy.Reason)
	if pc.dr != nil {
		pc.dr.RecordEvent("turn_policy_resolved", "ok",
			"turn envelope policy resolved",
			"The system chose the tool profile for this turn.",
			map[string]any{
				"tool_profile":    string(pc.policy.ToolProfile),
				"weight":          string(pc.policy.Weight),
				"reason":          pc.policy.Reason,
				"source_of_truth": string(percept.SourceOfTruth),
				"leans_live_web":  turnCl.LeansLiveWeb(),
			},
		)
	}
	trace.AnnotateTaskStateTrace(pc.tr, pc.synthesis)
	pc.tr.Annotate("turn_weight", string(pc.policy.Weight))
	pc.tr.Annotate("turn_policy_reason", pc.policy.Reason)
	// The send-obligation inputs and outcome, so a wrong obligation is attributable from the
	// trace (2026-12-05: a greeting took the obligation and no record held the margin).
	pc.tr.Annotate("communication_margin", turnCl.CommunicationMargin)
	pc.tr.Annotate("intent_social_margin", turnCl.IntentSocialMargin)
	pc.tr.Annotate("communication_obligation", communicationObligationLabel(pc.policy))
	pc.tr.EndSpan("ok")

	if pc.cfg.TaskOperatingState != "" || pc.cfg.DecompositionGate {
		gateDecision := MapPlannedAction(pc.synthesis, pc.decomp)
		switch gateDecision {
		case ActionGateDelegate:
			if pc.decomp.Decision == DecompCentralized {
				pc.decomp.Decision = DecompDelegated
				log.Debug().Str("session", pc.session.ID).Msg("planner upgraded decision to delegation")
			}
		case ActionGateSpecialistPropose:
			if pc.decomp.Decision == DecompCentralized {
				pc.decomp.Decision = DecompSpecialistProposal
				log.Debug().Str("session", pc.session.ID).Msg("planner upgraded decision to specialist proposal")
			}
		}
	}

	if len(verificationSubgoalsHint) == 0 {
		verificationSubgoalsHint = verificationSubgoals(pc.operatorText())
	}
	if pc.session != nil {
		verificationSubgoalsHint = p.populateSessionVerificationHints(pc, percept, turnCl, verificationSubgoalsHint)
	}
	trace.AnnotatePerceptionTrace(pc.tr, percept)
	p.recordTaskSynthesisDiagnostics(pc, percept)

	// Persist the synthesis as a plan entry in working memory so later turns
	// can see the current task's executive state. Record only
	// when we have real subgoals on a non-conversational turn so casual replies
	// do not pollute Executive State.
	if shouldRecordTaskSynthesisPlan(pc.synthesis.Intent, verificationSubgoalsHint) && pc.session != nil && p.store != nil {
		p.recordTaskSynthesisPlan(ctx, pc, verificationSubgoalsHint)
	}
}

// shouldRecordTaskSynthesisPlan returns true only when synthesis produced real
// verification subgoals for a non-conversational turn.
func shouldRecordTaskSynthesisPlan(intent string, subgoals []string) bool {
	return len(subgoals) > 0 && intent != "conversational"
}

// recordTaskSynthesisPlan persists the synthesized plan into working memory
// so that context assembly and subsequent turns can consume
// structured executive state. When the new plan differs from a prior plan
// for the same task, a decision_checkpoint is also recorded capturing the
// subgoal diff so operators can audit every plan revision.
func (p *Pipeline) recordTaskSynthesisPlan(ctx context.Context, pc *pipelineContext, subgoals []string) {
	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	payload := agentmemory.PlanPayload{
		Subgoals:   append([]string(nil), subgoals...),
		Intent:     pc.synthesis.Intent,
		Complexity: pc.synthesis.Complexity,
	}
	if pc.decomp != nil && len(pc.decomp.Subtasks) > 0 {
		steps := make([]string, 0, len(pc.decomp.Subtasks))
		for _, sub := range pc.decomp.Subtasks {
			trimmed := strings.TrimSpace(sub)
			if trimmed != "" {
				steps = append(steps, trimmed)
			}
		}
		payload.Steps = steps
	}

	// The operator's own words: pc.content may carry the framework's follow-up expansion, and this
	// entry is shown back to the model in Active Memory on later turns.
	content := strings.TrimSpace(pc.operatorText())
	if content == "" {
		content = "task plan"
	}
	if len(content) > 200 {
		content = textutil.TruncateBytes(content, 200)
	}

	// Before replacing the plan, detect a meaningful change vs any prior plan
	// for this task so a decision_checkpoint can capture the revision.
	var addedSubgoals, removedSubgoals []string
	priorState, _ := mm.LoadExecutiveState(ctx, pc.session.ID, pc.taskID)
	if priorState != nil && len(priorState.Plans) > 0 {
		prior := priorState.Plans[0]
		priorSubgoals := extractPlanSubgoals(prior)
		addedSubgoals, removedSubgoals = diffPlanSubgoals(priorSubgoals, subgoals)
		if len(addedSubgoals) > 0 || len(removedSubgoals) > 0 {
			checkpointContent := summarizePlanChange(addedSubgoals, removedSubgoals)
			checkpointPayload := agentmemory.DecisionCheckpointPayload{
				Chosen:     strings.Join(subgoals, " ; "),
				Considered: priorSubgoals,
				Rationale:  "task synthesis revised plan subgoals",
			}
			if err := mm.RecordDecisionCheckpoint(ctx, pc.session.ID, pc.taskID, checkpointContent, checkpointPayload); err != nil {
				log.Debug().Err(err).Msg("executive: record decision checkpoint failed")
			}
		}
	}

	if err := mm.RecordPlan(ctx, pc.session.ID, pc.taskID, content, payload); err != nil {
		log.Debug().Err(err).Msg("executive: record plan failed")
		return
	}
	trace.AnnotateExecutivePlanWrite(pc.tr, pc.taskID, subgoals, addedSubgoals, removedSubgoals)
	log.Debug().
		Str("session", pc.session.ID).
		Str("task", pc.taskID).
		Int("subgoal_count", len(subgoals)).
		Int("added", len(addedSubgoals)).
		Int("removed", len(removedSubgoals)).
		Str("category", "executive_write").
		Msg("executive plan recorded")
}

// extractPlanSubgoals pulls the subgoals slice out of a plan entry's payload,
// returning nil if the payload is missing or malformed.
func extractPlanSubgoals(entry agentmemory.ExecutiveEntry) []string {
	if entry.Payload == nil {
		return nil
	}
	raw, ok := entry.Payload["subgoals"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// diffPlanSubgoals returns the subgoals added and removed between two
// plan revisions. Comparison is case-insensitive and whitespace-normalized.
func diffPlanSubgoals(before, after []string) (added, removed []string) {
	normalize := func(items []string) map[string]string {
		out := make(map[string]string, len(items))
		for _, item := range items {
			key := strings.TrimSpace(strings.ToLower(item))
			if key != "" {
				out[key] = item
			}
		}
		return out
	}
	beforeSet := normalize(before)
	afterSet := normalize(after)
	for key, original := range afterSet {
		if _, ok := beforeSet[key]; !ok {
			added = append(added, original)
		}
	}
	for key, original := range beforeSet {
		if _, ok := afterSet[key]; !ok {
			removed = append(removed, original)
		}
	}
	return added, removed
}

// summarizePlanChange builds a short human-readable content string for a
// decision_checkpoint entry.
func summarizePlanChange(added, removed []string) string {
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "added: "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		parts = append(parts, "removed: "+strings.Join(removed, ", "))
	}
	if len(parts) == 0 {
		return "plan revised"
	}
	summary := "plan revised: " + strings.Join(parts, "; ")
	if len(summary) > 200 {
		summary = textutil.TruncateBytes(summary, 200)
	}
	return summary
}

// populateSessionVerificationHints resolves artifact/inspection/destination
// targets and writes the per-turn verification hints, force-tool-call flag, and
// perception artifact onto the session. Returns the normalized subgoal hints.
// Extracted verbatim from stageDecomposition (~120-line function cap).
func (p *Pipeline) populateSessionVerificationHints(pc *pipelineContext, percept perception.PerceptionArtifact, turnCl classify.TurnClassification, verificationSubgoalsHint []string) []string {
	artifactContract := artifacts.ParseArtifactPromptContract(pc.content)
	previousInspectionRoots := pc.session.InspectionTargetRoots()
	roots := p.currentRoots()
	inspectionTarget := ResolveInspectionTarget(pc.content, pc.session.Workspace, roots.AllowedPaths, turnCl)
	sourceCodeTarget := ResolveSourceCodeTarget(pc.content, roots.CurrentRoot, roots.AllowedPaths)
	destinationTarget := ResolveFilesystemDestination(pc.content, pc.session.Workspace, roots.AllowedPaths, roots.ObsidianVault)
	verificationSubgoalsHint = normalizeSemanticSubgoals(verificationSubgoalsHint)
	pc.tr.Annotate("verification_subgoals", verificationSubgoalsHint)
	pc.session.SetTaskVerificationHints(
		pc.synthesis.Intent,
		pc.synthesis.Complexity,
		pc.synthesis.PlannedAction,
		verificationSubgoalsHint,
	)
	pc.session.SetRequiredActionEvidence(requiredActionEvidenceForTurn(pc.policy, pc.synthesis))
	// Tool grounding is shaping, not force. The embedding classifier's verdict
	// becomes a note in the first request (stageToolExecutionNote). It does not
	// set tool_choice=required: on loyd (turns 554ea9c0, 0d2e2cba, 2026-11-18)
	// the forced request was ignored, rejected and retried, and the turn failed.
	pc.toolGrounded = pc.policy.Weight != turnpolicy.TurnWeightLight &&
		len(pc.session.RequiredActionEvidence()) == 0 &&
		turnCl.RequiresToolGrounding()
	pc.session.SetSourceArtifacts(artifactContract.SourceInputs)
	pc.session.SetExpectedArtifactPaths(artifacts.ExpectedArtifactPaths(pc.content))
	pc.session.SetExpectedSourceURLs(artifacts.ExpectedSourceURLs(pc.content))
	inspectionSummary := inspectionTarget.PromptSummary
	if strings.TrimSpace(inspectionSummary) == "" {
		inspectionSummary = sourceCodeTarget.PromptSummary
	}
	pc.session.SetInspectionTargetSummary(inspectionSummary)
	inspectionRoots := inspectionTarget.ResolvedPaths
	if len(inspectionRoots) == 0 && strings.TrimSpace(sourceCodeTarget.ResolvedRoot) != "" {
		inspectionRoots = []string{sourceCodeTarget.ResolvedRoot}
	}
	if len(inspectionRoots) == 0 && len(previousInspectionRoots) == 1 && referencesPriorInspectionRoot(pc.content) {
		inspectionRoots = previousInspectionRoots
		inspectionSummary = turntext.InspectionShapingContinuation(previousInspectionRoots[0])
		pc.session.SetInspectionTargetSummary(inspectionSummary)
	}
	pc.session.SetInspectionTargetRoots(inspectionRoots)
	pc.session.SetDestinationTargetSummary(destinationTarget.PromptSummary)
	pc.session.SetDestinationTargetRoot(destinationTarget.ResolvedRoot)

	// Build and stash the unified perception artifact (Milestone 2)
	// so downstream stages consume a single classifier output.
	pc.session.SetPerception(
		string(percept.SourceOfTruth),
		percept.RequiredMemoryTiers,
		percept.FreshnessRequired,
	)
	return verificationSubgoalsHint
}

// recordTaskSynthesisDiagnostics emits the task_synthesis_completed event and,
// on procedural uncertainty, the applied_learning_retrieval_planned event.
// Extracted verbatim from stageDecomposition (~120-line function cap).
func (p *Pipeline) recordTaskSynthesisDiagnostics(pc *pipelineContext, percept perception.PerceptionArtifact) {
	if pc.dr != nil && pc.session != nil {
		pc.dr.RecordEvent("task_synthesis_completed", "ok",
			"task synthesis classified the turn before routing",
			"The system classified the task and selected an initial turn envelope.",
			map[string]any{
				"intent":                      pc.synthesis.Intent,
				"complexity":                  pc.synthesis.Complexity,
				"planned_action":              pc.synthesis.PlannedAction,
				"retrieval_needed":            pc.synthesis.RetrievalNeeded,
				"retrieval_reason":            pc.synthesis.RetrievalReason,
				"procedural_uncertainty":      pc.synthesis.ProceduralUncertainty,
				"capability_fit":              pc.synthesis.CapabilityFit,
				"unmatched_capability_tokens": append([]string(nil), pc.synthesis.UnmatchedCapabilityTokens...),
				"turn_weight":                 string(pc.policy.Weight),
				"turn_policy_reason":          pc.policy.Reason,
			},
		)
		if pc.synthesis.ProceduralUncertainty {
			retrievalDecision := "used"
			status := "ok"
			userSummary := "The framework looked for prior experience before trying this task."
			operatorSummary := "applied-learning retrieval planned before inference"
			if !pc.synthesis.RetrievalNeeded {
				retrievalDecision = "skipped"
				status = "warning"
				userSummary = "The framework detected procedural uncertainty but skipped prior-experience retrieval."
				operatorSummary = "applied-learning retrieval skipped despite procedural uncertainty"
			}
			pc.dr.RecordEvent("applied_learning_retrieval_planned", status,
				operatorSummary,
				userSummary,
				map[string]any{
					"retrieval_decision":     retrievalDecision,
					"retrieval_reason":       pc.synthesis.RetrievalReason,
					"source_of_truth":        string(percept.SourceOfTruth),
					"required_memory_tiers":  append([]string(nil), percept.RequiredMemoryTiers...),
					"outcome_scope":          []string{"success", "failure", "partial"},
					"procedural_uncertainty": true,
				},
			)
		}
	}
}

// communicationObligationLabel names the send obligation a policy carries, for the trace.
func communicationObligationLabel(policy turnpolicy.TurnEnvelopePolicy) string {
	switch {
	case policy.RequireCommunication:
		return "required"
	case policy.SuggestCommunication:
		return "conditional"
	default:
		return "none"
	}
}
