package pipeline

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/llm"
	"kopos/internal/session"
)

// defaultTokenBudget is the target context window size in tokens for compaction.
const defaultTokenBudget = 8192

// lightweightRankedMaxTools caps the tool surface of a light turn. A light turn
// gets fewer tools, but the embedder still ranks which tools those are: the
// turn's word count must never decide which capabilities the model can see
// (loyd 2026-11-18: a short "message Zack" turn got no Slack send tool).
const lightweightRankedMaxTools = 6

// FinalizeStream runs post-turn pipeline work after streaming completes.
// This is the streaming-parity guarantee (Rule 7.2): the same post-turn
// behavior that runs for standard inference also runs for streaming.
//
// The SSE handler MUST call this after the chunk loop closes, passing
// the assembled full content. Without this call, streaming turns will
// not have memory ingestion, embeddings, observer dispatch, assistant
// message storage, or nickname refinement.
func (p *Pipeline) FinalizeStream(ctx context.Context, outcome *Outcome, assembledContent string) error {
	if outcome == nil || outcome.streamSession == nil {
		return nil
	}
	session := outcome.streamSession
	cfg := outcome.streamConfig
	if cfg == nil {
		defaultCfg := PresetStreaming()
		cfg = &defaultCfg
	}
	turnID := outcome.TurnID
	assembledContent = strings.TrimSpace(assembledContent)
	if assembledContent == "" {
		return p.finalizeStreamRejectEmpty(ctx, outcome, session, cfg, turnID)
	}
	if guarded, err, done := p.finalizeStreamApplyGuards(ctx, outcome, session, cfg, turnID, assembledContent); done {
		return err
	} else {
		assembledContent = guarded
	}
	outcome.Content = assembledContent

	// Store assistant response with topic tag. The streamed deltas have already
	// reached the user, so the request context is often cancelled (tab closed)
	// the instant FinalizeStream runs — persistAssistantMessage writes on a
	// non-cancellable context so the delivered answer cannot be dropped from
	// durable history by that disconnect (audit Group A, 2026-06-17).
	topicTag := p.deriveTopicTag(session, assembledContent)
	if _, storeErr := p.persistAssistantMessage(ctx, session, assembledContent, topicTag); storeErr != nil {
		// The streamed deltas already reached the user; record the persist failure
		// loudly (assistant_persist_failed) but continue post-turn work rather than
		// failing — the answer is delivered, not discarded (audit Group A).
		p.recordAssistantPersistFailed(ctx, outcome.streamDiagnostics, session, assembledContent, storeErr)
	}

	// Post-turn ingest (background, tracked by worker pool).
	if cfg.PostTurnIngest && p.ingestor != nil {
		sess := session
		p.bgWorker.Submit("streamIngestTurn", func(bgCtx context.Context) {
			p.ingestor.IngestTurn(bgCtx, sess)
		})
		p.submitCompactionDigest("streamCompactionDigest", sess)
	}

	// Post-turn embedding ingest + context checkpoint (background).
	p.PostTurnIngest(ctx, session, turnID, assembledContent)

	// Nickname refinement (background).
	if cfg.NicknameRefinement && session.TurnCount() >= 4 && p.refiner != nil {
		sess := session
		p.bgWorker.Submit("streamRefineNickname", func(bgCtx context.Context) {
			p.refiner.Refine(bgCtx, sess)
		})
	}

	p.annotateModelShiftNotice(ctx, outcome, session.ID, turnID)
	if dr := outcome.streamDiagnostics; dr != nil {
		dr.RecordEvent("response_finalized", "ok",
			"streaming final response selected for the turn",
			"The system finalized a streamed answer for this turn.",
			map[string]any{
				"content_len":   len(assembledContent),
				"selected_head": diagSnippet(assembledContent, 200),
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	if outcome.ModelShiftFrom != "" {
		p.dashNotify("model_shift", map[string]any{
			"session_id": session.ID,
			"turn_id":    turnID,
			"from":       outcome.ModelShiftFrom,
			"to":         outcome.ModelShiftTo,
			"degraded":   outcome.ModelShiftDegraded,
			"warning":    outcome.ModelShiftWarning,
		})
	}

	log.Debug().Str("session", session.ID).Int("content_len", len(assembledContent)).Msg("stream post-turn finalized")
	return nil
}

// FailStream records a stream that failed at the provider before producing an answer, and stores the
// turn's diagnostics. Such a stream never reaches FinalizeStream (the route writes the error and
// returns), so without this the failed model call, recorded in memory by the stream path, was lost
// and the turn left no stored trace of what failed it.
func (p *Pipeline) FailStream(ctx context.Context, outcome *Outcome, streamErr error) {
	if outcome == nil || outcome.streamDiagnostics == nil || streamErr == nil {
		return
	}
	dr := outcome.streamDiagnostics
	dr.SetSummaryField("session_id", outcome.SessionID)
	dr.SetSummaryField("turn_id", outcome.TurnID)
	if cfg := outcome.streamConfig; cfg != nil {
		dr.SetSummaryField("channel", cfg.ChannelLabel)
	}
	dr.SetSummaryField("status", diagStatusError)
	dr.SetSummaryField("primary_diagnosis", "stream_provider_failure")
	dr.SetSummaryField("user_narrative", "The model stream failed before it produced an answer.")
	dr.SetSummaryField("operator_narrative", "Every streaming provider candidate failed before content; see the model_attempt_finished events.")
	dr.RecordEvent("turn_failed", diagStatusError,
		"stream failed before content",
		"The model stream failed before it produced an answer.",
		map[string]any{"failure_class": "stream_provider_failure", "error": streamErr.Error()},
	)
	log.Warn().Str("session", outcome.SessionID).Str("turn_id", outcome.TurnID).Err(streamErr).
		Msg("stream failed before content")
	p.storeTurnDiagnostics(ctx, dr)
}

// finalizeStreamRejectEmpty records the empty-stream terminal failure and
// returns the appropriate error (a TerminalFailure when diagnostics are
// attached). Extracted verbatim from FinalizeStream (~120-line function cap).
func (p *Pipeline) finalizeStreamRejectEmpty(ctx context.Context, outcome *Outcome, session *Session, cfg *Config, turnID string) error {
	err := core.NewError(core.ErrGuardExhausted, "stream finalization rejected empty assistant content")
	log.Warn().Str("session", session.ID).Str("turn_id", turnID).Msg("stream finalization rejected empty assistant content")
	if dr := outcome.streamDiagnostics; dr != nil {
		dr.SetSummaryField("session_id", session.ID)
		dr.SetSummaryField("turn_id", turnID)
		dr.SetSummaryField("channel", cfg.ChannelLabel)
		dr.SetSummaryField("status", diagStatusDegraded)
		dr.SetSummaryField("primary_diagnosis", "empty_stream_finalization")
		dr.SetSummaryField("diagnosis_confidence", 0.95)
		dr.SetSummaryField("user_narrative", "The model stream ended without a usable answer, so the turn stopped before producing verified content.")
		dr.SetSummaryField("operator_narrative", "Streaming finalization rejected empty assistant content after the model stream closed.")
		dr.RecordEvent("turn_failed", diagStatusError,
			"stream finalization rejected empty assistant content",
			"The model stream ended without a usable answer.",
			map[string]any{
				"failure_class": "empty_stream_finalization",
			},
		)
		preSummary := dr.SummarySnapshot()
		for _, rec := range TerminalFailureRecommendations(err, preSummary) {
			dr.AddRecommendation(rec)
		}
		summary, events := dr.Finish(diagStatusDegraded)
		p.storeTurnDiagnostics(ctx, dr)
		return NewTerminalFailure(err, summary, events)
	}
	return err
}

// rejectedStreamPreviewBytes bounds the rejected-answer preview in the WARN log line. The full text goes
// to the turn_failed diagnostic event, which is the record an RCA reads.
const rejectedStreamPreviewBytes = 300

// streamRequestEvidence records the exact request a rejected stream answer was generated from:
// every message's role and text, the tool names offered, and the sampling the caller set. The
// answer alone cannot say why the model wrote it; the prompt can. Tool schemas are left out (names
// identify them, and the catalog is large); message text is kept whole, because that is the part an
// RCA has to read.
func streamRequestEvidence(req *llm.Request) map[string]any {
	if req == nil {
		return nil
	}
	msgs := make([]map[string]string, 0, len(req.Messages))
	chars := 0
	for _, m := range req.Messages {
		msgs = append(msgs, map[string]string{"role": m.Role, "content": m.Content})
		chars += len(m.Content)
	}
	names := make([]string, 0, len(req.Tools))
	for _, t := range req.Tools {
		names = append(names, t.Function.Name)
	}
	ev := map[string]any{
		"model":         req.Model,
		"messages":      msgs,
		"message_chars": chars,
		"tool_names":    names,
	}
	if req.Temperature != nil {
		ev["temperature"] = *req.Temperature
	}
	return ev
}

// finalizeStreamApplyGuards runs the central guard chain over the streamed
// content. done=true means the caller must return err (a terminal failure or
// empty-guarded rejection). done=false returns the guarded content to store.
// Extracted verbatim from FinalizeStream (~120-line function cap).
func (p *Pipeline) finalizeStreamApplyGuards(ctx context.Context, outcome *Outcome, session *Session, cfg *Config, turnID, assembledContent string) (string, error, bool) {
	guards := p.guardsForPreset(cfg.GuardSet)
	if guards == nil {
		return assembledContent, nil, false
	}
	guardCtx := p.buildGuardContext(session)
	guardResult := guards.ApplyFullWithContext(assembledContent, guardCtx)
	if guardResult.Blocked || guardResult.RetryRequested {
		reason := guardResult.BlockReason
		if reason == "" {
			reason = guardResult.RetryReason
		}
		if reason == "" {
			reason = "stream finalization guard rejected assistant content"
		}
		err := core.NewError(core.ErrGuardExhausted, "stream finalization rejected assistant content: "+reason)
		log.Warn().
			Str("session", session.ID).
			Str("turn_id", turnID).
			Strs("violations", guardResult.Violations).
			Str("reason", reason).
			Str("rejected_preview", truncatePreview(assembledContent, rejectedStreamPreviewBytes)).
			Msg("stream finalization rejected assistant content")
		if dr := outcome.streamDiagnostics; dr != nil {
			dr.SetSummaryField("session_id", session.ID)
			dr.SetSummaryField("turn_id", turnID)
			dr.SetSummaryField("channel", cfg.ChannelLabel)
			dr.SetSummaryField("status", diagStatusDegraded)
			dr.SetSummaryField("primary_diagnosis", "stream_guard_rejected")
			dr.SetSummaryField("diagnosis_confidence", 0.92)
			dr.SetSummaryField("user_narrative", "The streamed answer did not satisfy the required response contract, so the turn stopped before storing verified content.")
			dr.SetSummaryField("operator_narrative", "Streaming finalization rejected assistant content through the central guard chain.")
			dr.RecordEvent("turn_failed", diagStatusError,
				"stream finalization rejected assistant content",
				"The streamed answer did not satisfy the required response contract.",
				map[string]any{
					"failure_class": "stream_guard_rejected",
					"guard_reason":  reason,
					"violations":    guardResult.Violations,
					// The only copy: a rejected stream is never sent to the client nor stored as a message.
					"rejected_content": assembledContent,
					"request":          streamRequestEvidence(outcome.StreamRequest),
				},
			)
			preSummary := dr.SummarySnapshot()
			for _, rec := range TerminalFailureRecommendations(err, preSummary) {
				dr.AddRecommendation(rec)
			}
			summary, events := dr.Finish(diagStatusDegraded)
			p.storeTurnDiagnostics(ctx, dr)
			return "", NewTerminalFailure(err, summary, events), true
		}
		return "", err, true
	}
	guarded := strings.TrimSpace(guardResult.Content)
	if guarded == "" {
		return "", core.NewError(core.ErrGuardExhausted, "stream finalization rejected empty guarded assistant content"), true
	}
	return guarded, nil, false
}

// ── Inference Preparation (Rust parity) ───────────────────────────────────

// InferencePrep holds the result of BuildAndPrepareInference.
// Carries the selected model, trace annotations, and any system notes
// that should be injected before running the LLM.
type InferencePrep struct {
	SelectedModel string   // Model chosen by router or override
	SystemNotes   []string // System-level notes to inject (retrieval context, task state)
	Escalated     bool     // Whether model was escalated from a lower tier
	TraceModel    string   // Model name for trace annotation
	TraceProvider string   // Provider name for trace annotation
}

// BuildAndPrepareInference performs structured inference preparation:
// model selection, trace annotation, and system note collection.
// Matches Rust's build_and_prepare_inference().
//
// This is the boundary between pipeline orchestration and LLM execution:
// everything before this point is routing/context, everything after is inference.
func (p *Pipeline) BuildAndPrepareInference(ctx context.Context, cfg Config, session *Session, tr *TraceRecorder, turnID string) *InferencePrep {
	prep := &InferencePrep{}

	// Model selection: override takes precedence, then router.
	if cfg.ModelOverride != "" {
		prep.SelectedModel = cfg.ModelOverride
		prep.TraceModel = cfg.ModelOverride
		prep.TraceProvider = "override"
	} else if p.llmSvc != nil {
		// Use the router to select the best model.
		userContent := ""
		msgs := session.Messages()
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "user" {
				userContent = msgs[i].Content
				break
			}
		}
		target := p.llmSvc.Router().Select(&llm.Request{
			Messages: []llm.Message{{Role: "user", Content: userContent}},
		})
		model := llm.ModelSpecForTarget(target)
		if model == "" {
			model = p.llmSvc.Primary()
		}
		prep.SelectedModel = model
		prep.TraceModel = model
		prep.TraceProvider = "routed"
	}

	// Trace annotation.
	AnnotateInferenceTrace(tr, prep.TraceModel, prep.TraceProvider, prep.Escalated)

	return prep
}

// promptAsksOperationalStatus reports whether the user's prompt is a direct
// diagnostic/status question — "is anything broken?", "are you working?", "any
// errors?", "is everything ok?", and the like. Such a turn is NOT a lightweight
// social greeting: Conversation Mode must not suppress operational status when the
// user is explicitly asking about it (#9, answer-fidelity). Deliberately generous —
// a false positive merely skips the brevity suppression (harmless), while a false
// negative re-introduces the false-"everything's-fine" fidelity bug.
func promptAsksOperationalStatus(lowerPrompt string) bool {
	return containsAny(lowerPrompt,
		"broken", "is anything wrong", "anything wrong", "what's wrong", "whats wrong",
		"not working", "isn't working", "isnt working", "is it working", "are you working",
		"any error", "any issue", "any problem", "everything ok", "everything okay",
		"everything working", "is anything down", "anything down", "is anything off",
		"runtime status", "system status", "status check", "health check",
		"is the system", "are things working", "working properly", "functioning",
	)
}

// PrepareForInference performs post-retrieval preparation before inference:
// injects retrieval context as system notes and leaves final prompt compaction
// to request assembly.
// Matches Rust's prepare_for_inference().
func (p *Pipeline) PrepareForInference(ctx context.Context, session *Session, memoryBlock string, budgetTier int, policy TurnEnvelopePolicy) {
	// A short affirmation/continuation of a pending action is contextualized into
	// a continuation directive (SetTurnExecutionNote). Such a turn is NOT social
	// chitchat — framing it as a lightweight greeting makes the model answer with
	// a non-sequitur ("yes, go ahead" -> "Hey there!") and drops the pending
	// action. Suppress Conversation Mode whenever a continuation/correction
	// directive is active for the turn.
	if session != nil && policy.Weight == TurnWeightLight && session.TaskIntent() == "conversational" &&
		strings.TrimSpace(session.TurnExecutionNote()) == "" &&
		!promptAsksOperationalStatus(strings.ToLower(latestUserMessageContentForPipeline(session))) {
		// #9 (answer-fidelity): never inject the status-suppression directive when the
		// user is DIRECTLY asking about operational status ("is anything broken?", "are
		// you working?"). The semantic intent classifier can mislabel a diagnostic
		// question as conversational; suppressing the very status the user requested
		// produces a false "everything's fine". Suppress-unless-asked is defensible, but
		// here the user IS asking, so deliver the truth.
		session.AddSystemMessage("[Conversation Mode]\nReply briefly and naturally to a lightweight social or colloquial greeting. Do not mention sandbox state, workspace paths, vault access, memory state, or runtime status unless the user explicitly asks about them.")
	}

	// The user's names for things, as a trailing note on a turn that refers back to them. Set or
	// cleared every turn, so a note never outlives the turn it was made for.
	if session != nil {
		session.SetSessionNamesNote(sessionNamesNote(extractSessionNames(session.Messages()), latestUserMessageContentForPipeline(session)))
		// The operator's reply-only literal, so the answer judge cannot overrule a draft that IS
		// it (turn 47e6e5e5). Set or cleared every turn, like the note above.
		session.SetReplyOnlyLiteral(replyOnlyLiteralCased(latestUserMessageContentForPipeline(session)))
		// The turn's output contracts, restated after the instruction (outputContractNote says why).
		session.SetOutputContractNote(outputContractNote(latestUserMessageContentForPipeline(session)))
		// What earlier file searches and listings found, after the question on a turn that refers
		// back (findingsNote says why).
		session.SetSessionFindingsNote(findingsNote(session.PriorFindings(), latestUserMessageContentForPipeline(session)))
	}

	// 1. Inject memory retrieval context as a system note.
	// This was already done in the memory retrieval stage (session.SetMemoryContext),
	// but we ensure it's present in the messages.
	if memoryBlock != "" {
		// Memory context is already set; verify it appears in messages.
		found := false
		for _, m := range session.Messages() {
			if m.Role == "system" && strings.Contains(m.Content, "[Memory Context]") {
				found = true
				break
			}
		}
		if !found {
			// In front of the turn's user message, not after it: the user's instruction must be the
			// last thing the model reads (AddSystemMessageBeforeLatestUser).
			session.AddSystemMessageBeforeLatestUser("[Memory Context]\n" + memoryBlock)
		}
	}

	// 2. Context snapshot for checkpoint persistence (handled by post-turn).
	// The snapshot is persisted asynchronously in PostTurnIngest → maybeCheckpoint.
}

// submitCompactionDigest submits the runtime compaction digest producer to the
// background worker when the configured ingestor also implements the optional
// CompactionDigester capability. This runs the compaction engine off the
// critical path (same worker pool as IngestTurn), producing + storing a digest
// regardless of the soak-gated consumption flag. It is a no-op when the ingestor
// does not satisfy the capability (e.g. a test fake), so the always-required
// IngestTurn path is unaffected.
func (p *Pipeline) submitCompactionDigest(taskName string, sess *session.Session) {
	digester, ok := p.ingestor.(CompactionDigester)
	if !ok {
		return
	}
	// The producer reloads the persisted projection from the DB by id (it never reads
	// the live session), so there is nothing to snapshot and no race — just pass the id.
	sid := sess.ID
	p.bgWorker.Submit(taskName, func(bgCtx context.Context) {
		digester.RunCompactionDigest(bgCtx, sid)
	})
}
