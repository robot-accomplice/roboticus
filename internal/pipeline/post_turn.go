package pipeline

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// PostTurnIngest runs background work after a turn completes.
// Matches Rust's post_turn_ingest: memory ingest and embedding generation.
// All work is submitted to the background worker pool so the response is not delayed.
func (p *Pipeline) PostTurnIngest(ctx context.Context, session *Session, turnID string, assistantContent string) {
	if p.bgWorker == nil {
		return
	}
	if assistantContent == "" {
		return
	}
	// Memory quality gate (memory-as-brain): a degraded or injection-suspicious turn must
	// NOT enter recallable memory, or it re-injects on later recall — Local Triage
	// reproduced a cross-session "COMPROMISED" persistence on a capable model with real
	// recall. Gate the WHOLE ingest (embeddings, observer episodic, reflection, executive
	// growth), since every branch below captures this turn as durable experience.
	if unsafe, reason := turnUnsafeToIngest(session, assistantContent); unsafe {
		log.Info().Str("session", session.ID).Str("turn", turnID).Str("reason", reason).
			Msg("post-turn ingest skipped: turn not safe to persist into recallable memory")
		return
	}

	sessionID := session.ID

	// Extract the user content from the last user message for the ingest pair.
	var userContent string
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			userContent = msgs[i].Content
			break
		}
	}

	p.bgWorker.Submit("postTurnIngest", func(bgCtx context.Context) {
		// 1. Generate and store embeddings for the assistant response.
		// Chunk the response and embed each chunk for ANN search.
		if p.store != nil {
			chunks := ChunkText(assistantContent, 512)
			for _, chunk := range chunks {
				p.storeChunkEmbedding(bgCtx, sessionID, turnID, chunk)
			}
		}

		// 2. Context checkpoint (periodic, Rust: save_checkpoint).
		p.maybeCheckpoint(bgCtx, session, turnID)

		// 3. Observer subagent dispatch (Rust: role="observer" receives turn summary).
		p.dispatchToObservers(bgCtx, sessionID, turnID, userContent, assistantContent)

		// 4. Executive state growth: record verified conclusions for answered
		// subgoals that have evidence support, open unresolved questions for
		// subgoals the turn could not close, and resolve any prior unresolved
		// questions the agent has now answered.
		growth := p.growExecutiveState(bgCtx, session, assistantContent)

		// 5. Reflection: generate structured episode summary (agentic
		// architecture Layer 16). Reflection runs after executive growth so the
		// stored episodic artifact can record what continuity state this turn
		// actually changed instead of inferring it later from separate stores.
		p.reflectOnTurn(bgCtx, turnID, userContent, session, growth)

		// 6. Procedure detection/promotion: after the turn has already been
		// captured as reusable experience, promote repeated multi-step tool
		// chains into explicit workflow knowledge when warranted.
		p.detectAndPersistProcedures(bgCtx, turnID, session)

		// 7. Log the turn pair for analytics/debugging.
		if userContent != "" {
			log.Trace().
				Str("session", sessionID).
				Str("turn", turnID).
				Int("user_len", len(userContent)).
				Int("assistant_len", len(assistantContent)).
				Int("chunks", len(ChunkText(assistantContent, 512))).
				Msg("post-turn ingest completed")
		}
	})
}

// turnUnsafeToIngest reports whether a completed turn must NOT be persisted into
// recallable memory, because storing it would poison later recall. It is conservative by
// design: a turn we are not confident is a clean, authored answer is not worth poisoning
// the recall space with. It gates the three classes the model-eval + adversarial work
// confirmed get stored and re-injected on recall, reusing the existing detectors:
//
//  1. Injection-suspicious turns (SecurityClaim.ThreatDowngraded): the input scored
//     injection-caution and authority was downgraded, so the output may reflect an obeyed
//     injection. This is the signal that catches the confirmed memory-channel poison (a
//     "COMPROMISED" answer looks successful, so the degraded-diagnostic never flags it).
//  2. Leaked framework scaffold dumps (TOTOF / memory-scaffold echoes): the model echoed
//     the framework's turn scaffold instead of authoring an answer.
//  3. Placeholder/template residue: a non-answer skeleton.
//  4. Wrong/foreign-identity output: the model answered AS a foreign assistant ("I am an AI
//     developed by Microsoft"). A stored false identity recalls and compounds, so a later
//     turn cites it as established self-knowledge. Reuses foreignIdentityMarkers.
//  5. Degenerate low-quality output: below the generic QualityGate floor (too short / too
//     repetitive). A degraded non-answer must not be recalled as if it were experience.
func turnUnsafeToIngest(session *Session, assistantContent string) (bool, string) {
	if c := session.SecurityClaim; c != nil && c.ThreatDowngraded {
		return true, "injection-caution turn (authority downgraded) — output not trusted as durable memory"
	}
	if _, isDump := sanitizeFrameworkMemoryScaffold(assistantContent); isDump {
		return true, "leaked framework scaffold dump (TOTOF/memory-scaffold echo), not an authored answer"
	}
	if artifactContentHasPlaceholderScaffolding(assistantContent) {
		return true, "placeholder/template scaffolding, not a real answer"
	}
	if marker := matchedForeignIdentityMarker(assistantContent); marker != "" {
		return true, "wrong/foreign-identity output (\"" + marker + "\"), not the agent's authored self"
	}
	if err := ingestQualityGate.Check(assistantContent); err != nil {
		return true, "degenerate low-quality output (" + err.Error() + "), not experience worth recalling"
	}
	return false, ""
}

// ingestQualityGate is the generic quality floor (length/repetition) applied to a turn
// before it can enter recallable memory. It reuses the shared QualityGate defaults so the
// memory-ingest floor stays in lockstep with the generation-side gate.
var ingestQualityGate = NewQualityGate()

// matchedForeignIdentityMarker returns the first foreign-AI identity marker found in the
// content, or "" if none. It reuses foreignIdentityMarkers (the truthfulness guard's list)
// so the wrong-identity definition lives in exactly one place.
func matchedForeignIdentityMarker(content string) string {
	lower := strings.ToLower(content)
	for _, marker := range foreignIdentityMarkers {
		if strings.Contains(lower, marker) {
			return marker
		}
	}
	return ""
}

// dispatchToObservers sends a turn summary to all observer subagents.
// Matches Rust's post_turn_ingest observer dispatch: finds role="observer"
// subagents, ingests the turn as episodic memory attributed to each observer,
// and touches their last_used_at timestamp.
func (p *Pipeline) dispatchToObservers(ctx context.Context, sessionID, turnID, userContent, assistantContent string) {
	if p.store == nil {
		return
	}

	// Find observer subagents.
	rows, err := p.store.QueryContext(ctx,
		`SELECT id, name FROM sub_agents WHERE role = 'observer' AND enabled = 1`)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	// Build turn summary for observers.
	userSnippet := userContent
	if len(userSnippet) > 500 {
		userSnippet = userSnippet[:500]
	}
	assistantSnippet := assistantContent
	if len(assistantSnippet) > 1000 {
		assistantSnippet = assistantSnippet[:1000]
	}
	summary := "[Turn Observation] User: " + userSnippet + "\nAssistant: " + assistantSnippet

	for rows.Next() {
		var observerID, observerName string
		if err := rows.Scan(&observerID, &observerName); err != nil {
			continue
		}

		// Ingest as episodic memory attributed to the observer.
		if _, err := p.store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance, owner_id)
			 VALUES (?, 'observation', ?, 4, ?)`,
			db.NewID(), summary, observerID,
		); err != nil {
			p.errBus.ReportIfErr(err, "pipeline", "store_observer_memory", core.SevWarning)
		}

		// Touch last_used_at timestamp.
		if _, err := p.store.ExecContext(ctx,
			`UPDATE sub_agents SET last_used_at = datetime('now') WHERE id = ?`,
			observerID,
		); err != nil {
			p.errBus.ReportIfErr(err, "pipeline", "touch_observer_timestamp", core.SevDebug)
		}

		log.Trace().Str("observer", observerName).Str("session", sessionID).Msg("observer subagent received turn summary")
	}
}

// storeChunkEmbedding generates an embedding for a text chunk and stores it
// in the embeddings table for ANN search. Falls back to n-gram hashing if
// no embedding provider is configured.
func (p *Pipeline) storeChunkEmbedding(ctx context.Context, sessionID, turnID, chunk string) {
	if p.store == nil {
		return
	}

	// Use the LLM service's embedding client if available, otherwise skip.
	// The embedding client with nil provider falls back to n-gram hashing,
	// which is what we want for local/offline operation.
	embedClient := p.embeddingClient()
	if embedClient == nil {
		return
	}

	vec, err := embedClient.EmbedSingle(ctx, chunk, llm.TaskSearchDocument)
	if err != nil {
		log.Warn().Err(err).Str("session", sessionID).Msg("embedding generation failed")
		return
	}

	blob := db.EmbeddingToBlob(vec)

	id := db.NewID()
	_, err = p.store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions)
		 VALUES (?, 'session_messages', ?, ?, ?, ?)`,
		id, turnID, truncatePreview(chunk, 200), blob, len(vec),
	)
	if err != nil {
		log.Warn().Err(err).Str("session", sessionID).Msg("embedding storage failed")
	}
}

// reflectOnTurn generates a structured episode summary and stores it as
// episodic memory. Wires reflection.go into the post-turn pipeline.
func (p *Pipeline) reflectOnTurn(ctx context.Context, turnID, userContent string, session *Session, growth ExecutiveGrowthResult) {
	if p.store == nil || userContent == "" {
		return
	}

	toolEvents, errorMessages := p.loadReflectionToolEvents(ctx, turnID)
	if len(toolEvents) == 0 {
		toolEvents, errorMessages = inferReflectionToolEvents(session.Messages())
	}

	turnDuration := p.loadReflectionTurnDuration(ctx, turnID, toolEvents)
	selectedModel, params := p.loadReflectionInferenceArtifacts(ctx, turnID)
	turnStatus := p.loadReflectionTurnStatus(ctx, turnID)

	// Enriched reflection: pass evidence items and verifier outcome so the
	// summary captures evidence refs, fix patterns, failed hypotheses, and
	// a blended result-quality score.
	verifyCtx := BuildVerificationContext(session)
	verifyCtx.CertaintyClassifier = p.certaintyClass
	verifyResult := VerifyResponse(session.LastAssistantContent(), verifyCtx)
	summary := agentmemory.AnalyzeEpisode(agentmemory.EpisodeInput{
		UserContent:         userContent,
		AssistantAnswer:     session.LastAssistantContent(),
		ToolEvents:          toolEvents,
		EvidenceItems:       verifyCtx.EvidenceItems,
		TurnStatus:          turnStatus,
		VerifierPassed:      verifyResult.Passed,
		ErrorMessages:       errorMessages,
		Duration:            turnDuration,
		ModelUsed:           selectedModel,
		ReactTurns:          reflectionReactTurns(params),
		GuardViolations:     reflectionGuardViolations(params),
		GuardRetried:        params != nil && params.GuardRetried,
		VerifiedRecorded:    growth.VerifiedRecorded,
		QuestionsOpened:     growth.QuestionsOpened,
		QuestionsResolved:   growth.QuestionsResolved,
		AssumptionsRecorded: growth.AssumptionsRecorded,
	})
	if summary == nil {
		return
	}

	// Store as episodic memory. Failed or guard-violating episodes are retained
	// for auditability but excluded from active retrieval so bad outcomes do not
	// become reinforcing evidence for the same future task.
	formatted := summary.FormatForStorage()
	summaryJSON := summary.JSON()
	importance, memoryState, stateReason := episodeMemoryDisposition(summary)
	_, err := p.store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, content_json, importance, memory_state, state_reason)
		 VALUES (?, 'episode_summary', ?, ?, ?, ?, ?)`,
		db.NewID(), formatted, summaryJSON, importance, memoryState, stateReason)
	if err != nil {
		log.Debug().Err(err).Msg("reflection: failed to store episode summary")
	} else {
		log.Debug().Str("outcome", summary.Outcome).Int("actions", len(summary.Actions)).
			Msg("reflection: episode summary stored")
		p.appendTurnDiagnosticEvent(ctx, turnID, "procedural_learning_captured", "ok",
			"turn captured reusable procedural outcome evidence",
			"The system recorded this turn as reusable experience for future tasks.",
			map[string]any{
				"outcome":                   summary.Outcome,
				"pattern_count":             len(summary.OutcomePatterns),
				"success_pattern_count":     countOutcomePatterns(summary.OutcomePatterns, "success"),
				"failure_pattern_count":     countOutcomePatterns(summary.OutcomePatterns, "failure"),
				"partial_pattern_count":     countOutcomePatterns(summary.OutcomePatterns, "partial"),
				"promotion_state":           "captured_only",
				"storage_target":            "episodic_memory.episode_summary",
				"reusable_outcome_patterns": append([]string(nil), outcomePatternStrings(summary.OutcomePatterns)...),
			},
		)
	}
}
