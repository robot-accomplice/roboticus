// Code organization: part of package pipeline, split from pipeline_run_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"strings"

	agentmemory "roboticus/internal/agent/memory"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turnpolicy"

	"github.com/rs/zerolog/log"
)

// ── Stage 8: Authority resolution ──────────────────────────────────────

func (p *Pipeline) stageAuthority(_ context.Context, pc *pipelineContext) {
	pc.tr.BeginStage(trace.StageAuthorityResolution)
	secClaimCfg := p.currentSettings().SecurityClaim
	pc.secClaim = ResolveSecurityClaim(pc.cfg.AuthorityMode, pc.input.Claim, secClaimCfg)
	// Cron creator cap: a cron run can never exceed the authority of whoever created or last
	// changed the job. Applied to the RESOLVED claim, whatever path produced it, for the same
	// reason the caution cap below is: a cap applied inside one resolution branch is bypassed
	// by the next branch someone adds.
	creator := pc.input.CronCreatorAuthority
	if creator != nil {
		pc.secClaim = capCronCreatorAuthority(pc.secClaim, *creator)
	}
	// Injection-caution downgrade: cap authority at the configured ThreatCautionCeiling
	// (default External) regardless of HOW authority was resolved — config-based AND the
	// RBAC pre-resolved path. Capping only Operator->Peer let an RBAC-bound Peer keep Peer
	// authority + RiskCaution tools on injection-suspicious input while the config path was
	// downgraded to External — privilege escalation in the wrong direction.
	if pc.threatCaution {
		if capped, changed := applyThreatCautionCeiling(pc.secClaim.Authority, secClaimCfg.ThreatCautionCeiling); changed {
			pc.secClaim.Authority = capped
			pc.secClaim.ThreatDowngraded = true
			log.Warn().Str("session", pc.session.ID).Str("ceiling", capped.String()).Msg("authority reduced due to injection caution")
		}
	}
	pc.session.Authority = pc.secClaim.Authority
	pc.session.SecurityClaim = &pc.secClaim
	pc.tr.Annotate("authority", pc.secClaim.Authority.String())
	// Operator-only rule (core.SecurityClaim.InstructionRefused): the turn is still answered, but
	// no tool, direct stage or delegation runs. Record that here, once, so an RCA of "the EA did not
	// act" finds the reason on the trace instead of in per-call denials.
	if pc.secClaim.InstructionRefused() {
		pc.tr.Annotate("instruction_refused", true)
		log.Info().Str("session", pc.session.ID).Str("channel", pc.secClaim.Channel).
			Str("authority", pc.secClaim.Authority.String()).
			Msg("sender is not the operator; message is data, not an instruction")
	}
	if creator != nil {
		pc.tr.Annotate("cron_creator_authority", creator.String())
		log.Info().Str("session", pc.session.ID).
			Str("creator_authority", core.AuthorityName(*creator)).
			Str("run_authority", core.AuthorityName(pc.secClaim.Authority)).
			Bool("threat_downgraded", pc.secClaim.ThreatDowngraded).
			Msg("cron run authority resolved; capped at the job creator's authority")
	}
	if len(pc.secClaim.Sources) > 0 {
		sourceStrs := make([]string, len(pc.secClaim.Sources))
		for i, s := range pc.secClaim.Sources {
			sourceStrs[i] = s.String()
		}
		pc.tr.Annotate("claim_sources", strings.Join(sourceStrs, ","))
	}
	pc.tr.EndSpan("ok")
}

// capCronCreatorAuthority lowers a cron run's authority and ceiling to the job creator's
// authority. It only ever lowers: an Operator-created job still runs at the SelfGenerated that
// PresetCron resolves to, never above it.
func capCronCreatorAuthority(claim core.SecurityClaim, creator core.AuthorityLevel) core.SecurityClaim {
	if claim.Authority > creator {
		claim.Authority = creator
	}
	if claim.Ceiling > creator {
		claim.Ceiling = creator
	}
	return claim
}

// applyThreatCautionCeiling caps an authority level at the caution ceiling (default
// External) for EVERY resolution path — config-based and RBAC pre-resolved alike — so
// injection-suspicious input downgrades a privileged sender no matter how its authority
// was derived. External(0) < Peer < SelfGenerated < Operator, so an authority strictly
// above the ceiling is reduced to it. Returns the capped level and whether it changed.
func applyThreatCautionCeiling(authority, ceiling core.AuthorityLevel) (core.AuthorityLevel, bool) {
	if authority > ceiling {
		return ceiling, true
	}
	return authority, false
}

// ── Stage 8.5: Memory retrieval ────────────────────────────────────────

func (p *Pipeline) stageMemoryRetrieval(ctx context.Context, pc *pipelineContext) {
	ctx = core.WithChannelLabel(ctx, pc.cfg.ChannelLabel)
	ctx = core.WithSessionID(ctx, pc.session.ID)
	p.recallLessons(ctx, pc)
	retrievalStrat := tasksynth.DecideRetrievalStrategy(pc.synthesis, pc.session.TurnCount(), p.currentSettings().MemoryBudget)
	if !pc.policy.AllowRetrieval {
		retrievalStrat = tasksynth.RetrievalStrategy{
			Strategy: "none",
			Budget:   0,
			Reason:   "turn envelope policy selected a lightweight first pass",
		}
	}

	// Memory INDEX is the lightweight recall handle for retrieval-enabled turns.
	// When the turn envelope explicitly disables retrieval, long-term memory
	// handles must stay out of the prompt; otherwise stale prior episodes can
	// steer a focused action surface away from the current request.
	if pc.policy.AllowRetrieval && p.store != nil && !turnpolicy.ShouldKeepSocialTurnAmbientContextMinimal(pc.policy, pc.synthesis) {
		// Usefulness gate (#1): inject the index only when it has real rows. The old "No
		// memories stored yet" fallback was itself echoable scaffold (a weak model could parrot
		// it as its answer); an absent block is strictly better — the recall_memory tool stays
		// available so the model can still search on an empty corpus.
		if index := agenttools.BuildMemoryIndex(ctx, p.store, 20, pc.content); index != "" {
			pc.session.SetMemoryIndex(index)
		}
	}

	// Set on every turn, nil when the band holds no outside-author row (session/recalled_outside.go).
	pc.session.SetRecalledOutside(nil)
	if p.retriever != nil && retrievalStrat.Strategy != "none" {
		p.runMemoryRetrievalPass(ctx, pc, retrievalStrat)
	} else {
		p.recordSkippedMemoryRetrieval(pc, retrievalStrat)
	}

	p.populateActiveMemoryFallback(ctx, pc)
}

func (p *Pipeline) runMemoryRetrievalPass(ctx context.Context, pc *pipelineContext, retrievalStrat tasksynth.RetrievalStrategy) {
	pc.tr.BeginStage(trace.StageMemoryRetrieval)
	// M3.2: attach the active trace recorder to ctx so memory tier
	// methods can emit per-tier "retrieval.path.<tier>" annotations.
	// TraceRecorder satisfies memory.RetrievalTracer structurally.
	ctx = agentmemory.WithRetrievalTracer(ctx, pc.tr)
	// v1.0.6 P2-C: attach a typed-evidence sink so the retriever
	// hands back a structured view of the assembly. The executive-
	// subgoal and reflection writers read this instead of parsing the
	// rendered memory text for "[Retrieved Evidence]", "[Gaps]", etc.
	// markers. Nil-safe in every direction: retriever drops on empty
	// assembly, readers skip when no typed artifact landed.
	evidenceSink := &agentmemory.EvidenceSink{}
	ctx = agentmemory.WithEvidenceSink(ctx, evidenceSink)
	pc.memoryBlock = p.retriever.Retrieve(ctx, pc.session.ID, pc.content, retrievalStrat.Budget)
	if pc.memoryBlock != "" {
		pc.session.SetMemoryContext(pc.memoryBlock)
	}
	if evidenceSink.Evidence != nil {
		pc.session.SetVerificationEvidence(evidenceSink.Evidence)
	}
	pc.session.SetRecalledOutside(evidenceSink.Outside)
	fragmentCount := 0
	if pc.memoryBlock != "" {
		fragmentCount = strings.Count(pc.memoryBlock, "---") + 1
	}

	p.maybeBoostEarlyTurnPersonality(ctx, pc)
	annotateRetrievedMemoryTiers(pc, retrievalStrat, fragmentCount)
	pc.tr.EndSpan("ok")
}

func (p *Pipeline) maybeBoostEarlyTurnPersonality(ctx context.Context, pc *pipelineContext) {
	if pc.memoryBlock != "" || pc.session.TurnCount() > 3 {
		return
	}
	isSubagent, err := db.IsSubagentName(ctx, db.QuerierOrNil(p.store), pc.session.AgentID)
	if err != nil {
		log.Warn().Err(err).Str("agent_id", pc.session.AgentID).Msg("subagent role lookup failed during personality reinforcement check")
	}
	// Personality reinforcement on early turns (Rust parity) is reserved for
	// the operator-facing orchestrator. Subagents are execution workers and
	// should not receive persona reinforcement.
	if isSubagent {
		return
	}
	personalityBoost := "[Identity Reinforcement] This is an early turn in the conversation. " +
		"Your personality, voice, and behavioral directives from the system prompt are " +
		"your PRIMARY guide for tone, style, and approach. Embody them fully. Do not " +
		"fall back to generic AI assistant behavior. Respond as the character defined in " +
		"your system prompt, not as a generic helpful assistant."
	pc.session.AddSystemMessage(personalityBoost)
	pc.tr.Annotate("personality_boost", true)
}

func annotateRetrievedMemoryTiers(pc *pipelineContext, retrievalStrat tasksynth.RetrievalStrategy, fragmentCount int) {
	trace.AnnotateRetrievalStrategy(pc.tr, retrievalStrat.Strategy, retrievalStrat.Budget, fragmentCount)

	// Enriched memory trace: tier breakdown and budget consumption.
	tiersQueried := []string{retrievalStrat.Strategy}
	hitsPerTier := map[string]int{retrievalStrat.Strategy: fragmentCount}
	budgetConsumed := 0
	if pc.memoryBlock != "" {
		budgetConsumed = llm.EstimateTokens(pc.memoryBlock)
		for _, tier := range []string{"episodic", "semantic", "working", "procedural"} {
			count := strings.Count(pc.memoryBlock, "["+tier+"]")
			if count > 0 {
				if _, exists := hitsPerTier[tier]; !exists {
					tiersQueried = append(tiersQueried, tier)
				}
				hitsPerTier[tier] = count
			}
		}
	}
	trace.AnnotateMemoryTrace(pc.tr, tiersQueried, hitsPerTier, budgetConsumed)
	pc.tr.Annotate(trace.TraceNSRetrieval+".reason", retrievalStrat.Reason)
}

func (p *Pipeline) recordSkippedMemoryRetrieval(pc *pipelineContext, retrievalStrat tasksynth.RetrievalStrategy) {
	// A skipped retrieval is a decision too. Record it, so a turn that got no memory says why.
	pc.tr.BeginStage(trace.StageMemoryRetrieval)
	trace.AnnotateRetrievalStrategy(pc.tr, retrievalStrat.Strategy, retrievalStrat.Budget, 0)
	reason := retrievalStrat.Reason
	if p.retriever == nil {
		reason = "no memory retriever is configured"
	}
	pc.tr.Annotate(trace.TraceNSRetrieval+".reason", reason)
	pc.tr.EndSpan("skipped")
}

func (p *Pipeline) populateActiveMemoryFallback(ctx context.Context, pc *pipelineContext) {
	// Working/ambient fallback — runs ONLY when full retrieval did not populate
	// MemoryContext (strategy=="none", or Retrieve found no evidence). It used to run
	// UNCONDITIONALLY before Retrieve and was immediately overwritten — a wasted
	// second AssembleContext().Format() every retrieval turn (RCA #1 latency). As a
	// fallback it delivers the same active working state a lightweight/retrieval-empty
	// turn needs (TestPipeline_LightweightTurnStillReceivesActiveWorkingMemory) with a
	// single assembly. Guards match the prior pre-render exactly (AllowRetrieval +
	// retriever present); when retrieval succeeded its block already carries working+
	// ambient state, so skipping the fallback loses nothing.
	if !pc.policy.AllowRetrieval || p.retriever == nil || strings.TrimSpace(pc.session.MemoryContext()) != "" {
		return
	}
	activeBudget := p.currentSettings().ActiveContextBudget
	if activeBudget <= 0 {
		activeBudget = core.DefaultMemoryActiveContextBudgetTokens
	}
	if activeContext := retrieveActiveMemoryContext(ctx, p.retriever, pc.session.ID, activeBudget); activeContext != "" {
		pc.session.SetMemoryContext(activeContext)
		pc.tr.Annotate(trace.TraceNSRetrieval+".active_context", true)
	}
}

type activeMemoryRetriever interface {
	RetrieveActiveContext(ctx context.Context, sessionID string, budget int) string
}

func retrieveActiveMemoryContext(ctx context.Context, retriever MemoryRetriever, sessionID string, budget int) string {
	active, ok := retriever.(activeMemoryRetriever)
	if !ok {
		return ""
	}
	return active.RetrieveActiveContext(ctx, sessionID, budget)
}

// recordMessageAuthority stores the authority resolved for the turn's user message. Idle curation
// reads it: only a fact the principal stated (operator authority) can become durable
// (docs/design/dreaming-durable-facts.md). A failed write leaves the message with no record, which
// curation treats as not the principal's, so a failure can only withhold durability, never grant it.
func (p *Pipeline) recordMessageAuthority(ctx context.Context, pc *pipelineContext) {
	if pc.msgID == "" || p.store == nil {
		return
	}
	if err := db.NewSessionRepository(p.store).RecordMessageAuthority(ctx, pc.msgID, pc.secClaim.Authority.String()); err != nil {
		log.Warn().Err(err).Str("message_id", pc.msgID).Msg("could not record the message authority; its facts cannot become durable")
	}
}

// recallLessons sets the turn's lesson block: the principal's lessons on an operator turn, none on
// any other. It runs on every turn, whatever the retrieval strategy, because the block is part of the
// prompt's fixed head: a block that came and went with the strategy would change the head and cost
// the prompt cache on the turns between.
func (p *Pipeline) recallLessons(ctx context.Context, pc *pipelineContext) {
	block := ""
	if pc.session.Authority == core.AuthorityOperator {
		block = agentmemory.RecallLessons(agentmemory.WithRetrievalTracer(ctx, pc.tr), p.store, p.currentSettings().LessonRecall).Block
	}
	pc.session.SetLessons(block)
}
