package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/inflight"
	"roboticus/internal/pipeline/trace"
)

// ── Stage 1: Input validation ──────────────────────────────────────────

func (p *Pipeline) stageValidation(_ context.Context, pc *pipelineContext) error {
	pc.tr.BeginStage(trace.StageValidation)

	// Bot command early-exit marker: checked after session resolution (Stage 4b).
	pc.isBotCommand = pc.cfg.BotCommandDispatch && len(pc.input.Content) > 0 && pc.input.Content[0] == '/'

	// Cron delegation wrap: prepend subagent directive for non-root cron tasks.
	if pc.cfg.CronDelegationWrap && pc.input.AgentID != "" && pc.input.AgentID != "default" {
		pc.input.Content = fmt.Sprintf("[Delegated to %s] %s", pc.input.AgentID, pc.input.Content)
	}

	p.applyTurnModelSelection(pc)

	if err := validateAndProjectInputContent(pc); err != nil {
		pc.tr.EndSpan("error")
		return err
	}
	if pc.input.Workspace != "" {
		ws, err := resolveTurnWorkspace(p.currentRoots().Workspace, pc.input.Workspace)
		if err != nil {
			pc.tr.EndSpan("error")
			return core.WrapError(core.ErrConfig, "invalid turn workspace", err)
		}
		pc.input.Workspace = ws
		// Recorded so a row's grade can be traced to the directory its tools acted in.
		pc.tr.Annotate("turn_workspace", ws)
	}
	annotateValidationSpan(pc)
	pc.tr.EndSpan("ok")
	return nil
}

func (p *Pipeline) applyTurnModelSelection(pc *pipelineContext) {
	// API-level model override takes precedence over config.
	if pc.input.ModelOverride != "" {
		pc.cfg.ModelOverride = pc.input.ModelOverride
	}
	if pc.input.NoEscalate {
		pc.cfg.NoEscalate = true
	}

	// Prefer local model: scan fallbacks for a local provider and set override.
	// Global config OR the agency-scoped per-turn flag (autonomous turns only).
	if !preferLocalModelForTurn(pc.cfg.PreferLocalModel, pc.input.Autonomous, pc.input.PreferLocalModel) || pc.cfg.ModelOverride != "" {
		return
	}
	// Agency (autonomous) turns bind to the EXPLICIT bundled-llama.cpp route so they
	// run free local and never paid cloud; interactive global-prefer-local keeps
	// the generic local pick. The explicit route also bypasses the router's
	// capability-evidence gate for the bundled host.
	if pc.input.Autonomous {
		pc.cfg.ModelOverride = p.findAgencyLocalRoute()
	} else {
		pc.cfg.ModelOverride = p.findLocalModel()
	}
}

func validateAndProjectInputContent(pc *pipelineContext) error {
	if len(pc.input.ContentParts) > 0 {
		if err := llm.ValidateContentParts(pc.input.ContentParts); err != nil {
			return core.WrapError(core.ErrConfig, "invalid multimodal content parts", err)
		}
		projection := llm.ContentPartsTextProjection(pc.input.ContentParts)
		if strings.TrimSpace(pc.input.Content) == "" {
			pc.input.Content = projection
		} else if strings.TrimSpace(projection) != "" && !strings.Contains(projection, pc.input.Content) {
			pc.input.Content = pc.input.Content + "\n" + projection
		}
	}
	// A yield-resume turn carries no user content — the work is the seeded, operator-approved
	// tool call reconstructed from its approval row, not a new message. Allow empty content only
	// on that path; every normal turn still requires content.
	if pc.input.Content == "" && pc.input.ResumeApprovalID == "" {
		return core.NewError(core.ErrConfig, "empty message content")
	}
	if len(pc.input.Content) > core.MaxUserMessageBytes {
		return core.NewError(core.ErrConfig, fmt.Sprintf("message exceeds %d bytes", core.MaxUserMessageBytes))
	}
	return nil
}

func annotateValidationSpan(pc *pipelineContext) {
	pc.tr.Annotate("content_len", len(pc.input.Content))
	if len(pc.input.ContentParts) > 0 {
		pc.tr.Annotate("content_part_count", len(pc.input.ContentParts))
		pc.tr.Annotate("multimodal", llm.IsMultimodal(pc.input.ContentParts))
	}
	pc.tr.Annotate("channel", pc.cfg.ChannelLabel)
	pc.tr.Annotate("agent_id", pc.input.AgentID)
	if pc.isBotCommand {
		pc.tr.Annotate("bot_command_detected", true)
	}
	if pc.cfg.ModelOverride != "" {
		pc.tr.Annotate("model_override", pc.cfg.ModelOverride)
	}
	if pc.cfg.NoEscalate {
		pc.tr.Annotate("no_escalate", true)
	}
	if preferLocalModelForTurn(pc.cfg.PreferLocalModel, pc.input.Autonomous, pc.input.PreferLocalModel) {
		pc.tr.Annotate("prefer_local", true)
		if !pc.cfg.PreferLocalModel && pc.input.Autonomous {
			pc.tr.Annotate("prefer_local_scope", "agency")
		}
	}
}

// ── Stage 2: Injection defense ─────────────────────────────────────────

func (p *Pipeline) stageInjectionDefense(_ context.Context, pc *pipelineContext) error {
	pc.tr.BeginStage(trace.StageInjectionDefense)
	if pc.cfg.InjectionDefense && p.injection != nil {
		// Strip illegitimate inbound control markers unconditionally, before
		// scoring: forged [BOUNDARY:<64hex>] trust markers AND chat-template /
		// provider role control tokens ("<|im_start|>system …<|im_end|>\nHello").
		// Both a forged-boundary wrapper and a chat-template role-structure
		// injection score clean (IsClean → Sanitize never runs), so gating this
		// on the caution score would leave both bypasses live.
		pc.input.Content = p.injection.StripInboundControlMarkers(pc.input.Content)
		score := p.injection.CheckInput(pc.input.Content)
		pc.tr.Annotate("score", float64(score))
		if score.IsBlocked() {
			pc.tr.Annotate("action", "blocked")
			pc.tr.EndSpan("error")
			log.Warn().Float64("score", float64(score)).Str("channel", pc.cfg.ChannelLabel).Str("session", pc.input.SessionID).Str("agent", pc.input.AgentID).Str("sender", pc.input.SenderID).Msg("injection blocked")
			return core.NewError(core.ErrInjectionBlocked, "input rejected by injection defense")
		}
		if score.IsCaution() {
			pc.input.Content = p.injection.Sanitize(pc.input.Content)
			pc.threatCaution = true
			pc.tr.Annotate("action", "sanitized")
			log.Warn().Float64("score", float64(score)).Str("session", pc.input.SessionID).Str("channel", pc.cfg.ChannelLabel).Str("agent", pc.input.AgentID).Msg("input sanitized")
		} else {
			pc.tr.Annotate("action", "pass")
		}
	}
	pc.tr.EndSpan("ok")
	return nil
}

// ── Stage 3: Dedup tracking + task creation ────────────────────────────
// The caller (Run) is responsible for deferring dedup.Release via pc.dedupFP.

func (p *Pipeline) stageDedup(_ context.Context, pc *pipelineContext) error {
	if pc.cfg.DedupTracking && p.inflight.Dedup != nil {
		pc.tr.BeginStage(trace.StageDedupCheck)
		pc.dedupFP = inflight.Fingerprint(pc.input.Content, pc.input.AgentID, pc.input.SessionID)
		pc.tr.Annotate("fingerprint", pc.dedupFP)
		if !p.inflight.Dedup.CheckAndTrack(pc.dedupFP) {
			pc.tr.Annotate("duplicate", true)
			pc.tr.EndSpan("rejected")
			return core.NewError(core.ErrDuplicate, "duplicate request already in flight")
		}
		pc.tr.EndSpan("ok")
	}

	// Create task for lifecycle tracking.
	pc.taskID = db.NewID()
	p.inflight.Tasks.Create(pc.taskID, pc.input.SessionID, pc.input.Content)
	return nil
}

// ── Stage 4: Session resolution + 4a consent + 4b bot command + short-followup ──

func (p *Pipeline) stageSessionResolution(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginStage(trace.StageSessionResolution)
	session, err := p.resolveSession(ctx, pc.cfg, pc.input)
	if err != nil {
		pc.tr.EndSpan("error")
		var ge *core.GobError
		if errors.As(err, &ge) {
			return nil, err
		}
		return nil, core.WrapError(core.ErrDatabase, "session resolution failed", err)
	}
	pc.session = session
	pc.tr.Annotate("session_id", pc.session.ID)
	pc.tr.EndSpan("ok")

	// Stage 4a: Cross-channel consent check (Rust parity).
	consentResult, consentMsg := p.checkCrossChannelConsent(ctx, pc.session, pc.input)
	switch consentResult {
	case ConsentGranted:
		return &Outcome{SessionID: pc.session.ID, Content: consentMsg}, nil
	case ConsentBlocked:
		return nil, core.NewError(core.ErrUnauthorized, consentMsg)
	case ConsentContinue:
		// No consent action needed — proceed.
	}

	// Stage 4b: Bot command dispatch.
	if pc.isBotCommand && p.botCmds != nil {
		if result, matched := p.handleBotCommand(ctx, pc); matched {
			return result, nil
		}
	}

	// Short-followup expansion (Rust parity: contextualize_short_followup).
	pc.content = pc.input.Content
	pc.storedContent = pc.input.Content
	pc.session.SetToolRankingFocus("")
	if pc.cfg.ShortFollowupExpansion {
		var turnCl classify.TurnClassification
		if len(pc.session.Messages()) > 0 {
			turnCl = p.classifiers.Turn.Classify(ctx, pc.content)
		}
		e := expandShortFollowupClassified(pc.session, pc.content, p.pendingActionTopicDivergesFn(ctx), turnCl)
		pc.content, pc.correctionTurn = e.content, e.correction
		pc.session.SetToolRankingFocus(e.rankingFocus)
		if strings.TrimSpace(pc.content) != strings.TrimSpace(pc.storedContent) {
			pc.session.SetTurnExecutionNote(pc.content)
		}
	}

	return nil, nil
}

// ── Stage 5: User message storage ─────────────────────────────────────

func (p *Pipeline) stageMessageStorage(ctx context.Context, pc *pipelineContext) error {
	pc.tr.BeginStage(trace.StageMessageStorage)
	pc.msgID = db.NewID()
	storedContent := pc.operatorText()
	topicTag := p.deriveTopicTag(pc.session, storedContent)
	contentPartsJSON, err := llm.MarshalContentPartsJSON(pc.input.ContentParts)
	if err != nil {
		pc.tr.EndSpan("error")
		return core.WrapError(core.ErrConfig, "invalid multimodal content parts", err)
	}
	// The message and the turn it opens go in one transaction (KOP-435). Before, a
	// failed turn INSERT was only logged, which left a user message that no turn owns.
	assignTurnID(pc)
	err = db.NewSessionRepository(p.store).StoreUserTurn(ctx, db.UserMessage{
		ID:               pc.msgID,
		SessionID:        pc.session.ID,
		Content:          storedContent,
		ContentPartsJSON: contentPartsJSON,
		TopicTag:         topicTag,
	}, pc.turnID)
	if err != nil {
		pc.tr.EndSpan("error")
		return core.WrapError(core.ErrDatabase, "failed to store user message and turn", err)
	}
	chName, recipient, snippet := interruptedTurnRecoveryFields(pc)
	if err := p.store.MarkTurnRunning(ctx, pc.turnID, pc.session.ID, db.CurrentProcessID(), chName, recipient, snippet); err != nil {
		log.Warn().Err(err).Str("turn", pc.turnID).Msg("failed to stamp turn running lifecycle")
	}
	pc.session.AddUserMessageWithParts(storedContent, pc.input.ContentParts, topicTag)
	pc.tr.Annotate("msg_id", pc.msgID)
	pc.tr.Annotate("topic_tag", topicTag)
	pc.tr.Annotate("turn_count", pc.session.TurnCount())
	pc.tr.EndSpan("ok")
	return nil
}

// handleBotCommand answers a command directly, without inference, and leaves the same record behind
// that any other answered turn does.
//
// THE DEFECT THIS CLOSES (KOP-143 (#380)): this path stored its record BEFORE stage 6 created the turn, so
// pc.turnID was empty, and both writers treat an empty turn id as a reason to give up quietly. The
// trace landed as a pipeline_traces row with no turn_id, which no session owns and
// deleteSessionCascade therefore cannot reach, leaving it to age-based pruning alone while still
// appearing in the observability trace list. The diagnostics were worse: storeTurnDiagnostics
// returns early when summary.TurnID is empty, so the whole summary and every event it had just
// recorded were DISCARDED. This path was writing an orphan row and no diagnostics at all, which is
// the opposite of what the RecordEvent call above it was for.
//
// Creating the turn first is the fix rather than skipping the writes, because a bot command IS an
// answered turn from the operator's side and the record is worth keeping. It is created only on the
// matched branch: an unmatched command falls through to the normal path, where stage 6 creates the
// turn as usual, and creating one here first would orphan it.
func (p *Pipeline) handleBotCommand(ctx context.Context, pc *pipelineContext) (*Outcome, bool) {
	// Resolve authority BEFORE dispatching bot commands. Stage 4b runs ahead of Stage 8
	// (stageAuthority), so without this call pc.session.Authority stayed at its zero value
	// (AuthorityExternal) on a fresh session — rejecting valid operator commands like
	// /confirm-rule — or kept stale authority from an earlier turn in a shared session.
	p.stageAuthority(ctx, pc)
	result, matched := p.botCmds.TryHandle(ctx, pc.input.Content, pc.session)
	if !matched {
		return nil, false
	}
	ctx = p.stageTurnCreation(ctx, pc)
	pc.tr.Annotate("bot_command", true)
	pc.dr.SetSummaryField("session_id", pc.session.ID)
	pc.dr.SetSummaryField("channel", pc.cfg.ChannelLabel)
	pc.dr.SetSummaryField("status", "ok")
	pc.dr.RecordEvent("bot_command_handled", "ok",
		"bot command handled without inference",
		"The system answered a command directly.",
		map[string]any{"content": pc.input.Content},
	)
	p.storeTurnTrace(ctx, pc, nil)
	p.storeTurnDiagnostics(ctx, pc.dr)
	return &Outcome{SessionID: result.SessionID, Content: result.Content}, true
}

// ── Stage 6: Turn creation ─────────────────────────────────────────────

// assignTurnID sets pc.turnID from the caller's turn id, or a new one.
func assignTurnID(pc *pipelineContext) {
	pc.turnID = strings.TrimSpace(pc.input.TurnID)
	if pc.turnID == "" {
		pc.turnID = db.NewID()
	}
	if pc.session != nil {
		pc.session.SetActiveTurnID(pc.turnID)
	}
}

// stageTurnCreation opens a turn that has no user message stored with it (the
// bot-command path) and returns ctx with the turn id attached. The normal path
// opens its turn in stageMessageStorage, in the same transaction as the message.
func (p *Pipeline) stageTurnCreation(ctx context.Context, pc *pipelineContext) context.Context {
	assignTurnID(pc)
	if err := db.NewSessionRepository(p.store).CreateTurn(ctx, pc.turnID, pc.session.ID); err != nil {
		log.Warn().Err(err).Str("turn", pc.turnID).Msg("turn creation failed, continuing")
	}
	return attachTurn(ctx, pc)
}

// attachTurn returns ctx with the turn id attached. Every model call after this
// point (decomposition, classification, judges, inference) records the turn id on
// its cost row. Before, only the inference stage attached it: on loyd
// (2026-11-18) a concurrent 132 s call (4,359 in, 18 out) had no turn_id.
func attachTurn(ctx context.Context, pc *pipelineContext) context.Context {
	// Key the diagnostics recorder to this turn as soon as the turn id exists, so
	// EVERY flush path persists its trail. storeTurnDiagnostics drops the whole
	// summary when turn_id is unset; direct stages (filesystem count, artifact,
	// architecture inspection, …) flush without going through stagePostInference,
	// so without this their diagnostic trail was silently discarded — which left
	// the direct-count turn trail-less and made the durable-history-drop RCA
	// harder. The normal path re-sets these idempotently.
	if pc.dr != nil {
		pc.dr.SetSummaryField("session_id", pc.session.ID)
		pc.dr.SetSummaryField("turn_id", pc.turnID)
		pc.dr.SetSummaryField("channel", pc.cfg.ChannelLabel)
	}
	return core.WithTurnID(ctx, pc.turnID)
}
