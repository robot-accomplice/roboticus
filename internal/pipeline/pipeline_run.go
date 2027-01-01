// Code organization: part of package pipeline, split from pipeline.go (~500-line cap).
package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/proc"

	"github.com/rs/zerolog/log"
)

// Run executes the full pipeline with the given config and input.
//
// STAGE ORDER. This list is the authority. Three sources used to disagree -- the README said 12,
// a dependency matrix in stage_deps.go said 17, and the inline markers said something else again --
// so any reference to "stage 11" resolved differently depending on which one the reader trusted.
// The matrix is gone (KOP-129 (#363)) and the README is generated against this list (KOP-134 (#368)).
//
// A stage NUMBER is a stable identifier, not a position. New work inserted between two stages takes
// a decimal rather than renumbering its successors, because these numbers are cited in comments,
// docs and issue threads, and renumbering silently invalidates every one of them. That is why the
// sequence has 7.5 and 11.65 in it and why it should stay that way.
//
//  1. Input validation (addressability, bot command, delegation wrap, size)
//  2. Injection defense (L1 score, L2 sanitize)
//  3. Dedup tracking (reject concurrent identical requests)
//  4. Session resolution (find/create, consent, short-followup expansion)
//  5. User message storage (with topic tag derivation)
//  6. Turn creation (pre-create turn record in DB)
//  7. Decomposition gate (classify + potentially delegate)
//     7.5 Task synthesis
//  8. Authority resolution (threat-aware RBAC)
//     8.5 Memory retrieval
//  9. Delegated execution (orchestrate-subagents if delegation decided)
//  10. Skill-first fulfillment (Creator-only, channel-only)
//  11. Shortcut dispatch (acknowledgements, identity, /help)
//     11.5 Cache check
//     11.6 Tool pruning (query-time semantic ranking + budget)
//     11.65 Hippocampus summary (database surface ambient note)
//     11.75 Prepare inference context
//  12. Inference (standard ReAct or streaming)
//     12.5 Post-inference (cache store, empty guard, trace, task complete)
//  13. Guard chain → Post-turn ingest → Response
func (p *Pipeline) Run(ctx context.Context, cfg Config, input Input) (outcome *Outcome, err error) {
	if p.store == nil {
		return nil, core.NewError(core.ErrConfig, "pipeline requires a database store")
	}
	// Tag the inference/request persistence path so its writes are accounted as a
	// CRITICAL writer (never yields the serialized writer) — the user is waiting on
	// it. Diagnostics writes inside the pipeline run on their own persistenceContext
	// and stay tagged "diagnostics" (background), so they remain separable here.
	turnsInFlight.Add(1)
	defer turnsInFlight.Add(-1)
	ctx = core.WithDBWriter(ctx, core.DBWriterPipelinePersist)
	input = withPresetToolSurface(cfg, input)

	pc := &pipelineContext{
		cfg:        cfg,
		input:      input,
		start:      time.Now(),
		tr:         trace.NewTraceRecorder(),
		dr:         turndiag.NewTurnDiagnosticsRecorder("", "", cfg.ChannelLabel),
		procGroup:  proc.NewTurnGroup(),
		rateLimits: llm.NewRateLimitCollector(),
	}
	// Bind the turn's rate-limit collector so EVERY provider response this turn makes is
	// observed, not just the one that failed. Throttling shows in the approach: providers
	// degrade before they reject, so a failure-only record can report ample headroom at
	// the instant things broke while missing that headroom had been falling for minutes
	// (KOP-191 (#439)).
	ctx = llm.WithRateLimitCollector(ctx, pc.rateLimits)
	// Bind it to the DIAGNOSTICS RECORDER too: the flush is the one path every turn takes,
	// including turns that fail before any post-inference stage runs.
	pc.dr.AttachRateLimitCollector(pc.rateLimits)
	// Bind the turn's process-group set to the context every stage and every tool runs under. This
	// is the writer side of finalizeTurn's reap: a tool that spawns a subprocess registers it here
	// (proc.RunInTurn) and the turn reaps the whole tree on exit, however the turn ends.
	ctx = proc.WithTurnGroup(ctx, pc.procGroup)
	// Derive the turn's OWN cancelable context so a co-located surface can stop it from outside via
	// the TurnCanceller registry (an operator stop, or the listen session's barge-in). The cancel is
	// registered under the turn id once stage 6 mints it, and cleared in finalizeTurn. The defer is
	// the leak guard context.WithCancel requires: every path through Run releases the context, and it
	// runs before finalizeTurn (LIFO) whose writes use an independent persistence context.
	ctx, cancelRun := context.WithCancel(ctx)
	pc.cancelRun = cancelRun
	defer cancelRun()
	// A failing run returns a nil Outcome, which discards the session and turn at exactly the moment
	// a caller most needs them: to ask the database what the turn actually DID before it stopped.
	// Wrapped once here rather than at each `return nil, err`, so a stage added later is covered
	// without anyone remembering. See TurnError.
	defer func() {
		if pc.session != nil {
			err = turndiag.AnnotateTurnError(err, pc.session.ID, pc.turnID)
		}
	}()
	// Every exit path ends the turn here: success, error and cancellation alike. See
	// turn_finalize.go for why the closing calls cannot stay on the success path.
	//
	// A panicking stage never reaches its `outcome, err = ...` assignment, so the named err is
	// still nil while the stack unwinds - and net/http recovers the handler goroutine at the
	// request boundary, so the daemon survives and the deferred finalizeTurn would otherwise take
	// the success branch and call tasks.Complete on a crash, the most abnormal ending there is.
	// Recover here and finalize with a synthesized error instead. A panic is the turn's own crash,
	// not a cancellation, so the synthesized error is deliberately NOT an interruption: it must
	// record the turn FAILED. Then re-panic with the original value so the request-boundary
	// recovery and its logging still see it - the panic is surfaced, never swallowed. finalizeTurn
	// runs exactly once (it guards on pc.finalized). The session-lock, dedup and watchdog releases
	// are deferred AFTER this one, so they have already run by the time this recover fires; the
	// re-panic skips no release a normal return would have made.
	defer func() {
		if r := recover(); r != nil {
			p.finalizeTurn(ctx, pc, fmt.Errorf("pipeline: recovered panic: %v", r))
			panic(r)
		}
		p.finalizeTurn(ctx, pc, err)
	}()
	log.Info().Str("channel", pc.cfg.ChannelLabel).Str("agent", pc.input.AgentID).Msg("pipeline started")
	p.dashNotify("agent_working", map[string]string{
		"agent_id": pc.input.AgentID, "workstation": "llm", "skill": "inference",
	})

	// v1.0.6: per-stage liveness watchdog. If any single stage runs
	// longer than stageLivenessThreshold, a goroutine logs which
	// stage is in-flight and how long it's been running. This turns
	// the cold-start hang reported in the v1.0.5 fresh-state soak
	// (where the first turn started but never completed and the
	// operator had no signal about which stage was stalling) into
	// an actionable log line: operators can now identify the stuck
	// stage from the daemon's running output rather than having to
	// kill -QUIT and parse a goroutine dump.
	//
	// The watchdog runs at stageLivenessProbeInterval and re-checks
	// the in-flight span; if it's the SAME span as the previous
	// probe AND it's exceeded the threshold, log it. Polls are
	// cheap (one RWMutex.RLock + tiny snapshot copy) so the
	// instrumentation has no measurable steady-state cost.
	//
	// The watchdog cannot tell a stalled stage from a stage waiting on a PERSON, so the turn
	// carries a human-wait marker that the approval gate sets while it blocks. Installed here,
	// before the watchdog starts and before any stage runs, so every descendant context has it.
	pc.humanWait = &core.HumanWait{}
	ctx = core.WithHumanWait(ctx, pc.humanWait)
	// Deduplicate identical (version, task, text) EmbedSingle calls across turn classifiers,
	// follow-up checks, and retrieval stages within a single turn.
	ctx = llm.WithEmbedCache(ctx)

	watchdogDone := make(chan struct{})
	go p.runStageWatchdog(ctx, pc, watchdogDone)
	defer close(watchdogDone)

	// Stages 1-2: validation + injection defense.
	if err := p.stageValidation(ctx, pc); err != nil {
		return nil, err
	}
	if err := p.stageInjectionDefense(ctx, pc); err != nil {
		return nil, err
	}

	// Stage 3: dedup + task creation. Dedup release is deferred here in Run()
	// because stage methods must not defer across the call boundary.
	if err := p.stageDedup(ctx, pc); err != nil {
		return nil, err
	}
	if pc.dedupFP != "" {
		defer p.inflight.Dedup.Release(pc.dedupFP)
	}

	lockStart := time.Now()
	heldSessionID, releaseSessionLock := p.acquireSessionSerializationLock(ctx, pc.cfg, pc.input)
	defer releaseSessionLock()
	if waitedMs := time.Since(lockStart).Milliseconds(); waitedMs >= 50 && pc.dr != nil {
		pc.dr.RecordEvent("session_lock_acquired", "info",
			"waited for prior turn on this session to finish",
			"Another turn in this session was already running; this turn waited in queue before starting.",
			map[string]any{"waited_ms": waitedMs},
		)
	}

	// Stage 4: session resolution, consent, bot command, short-followup.
	if out, err := p.stageSessionResolution(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if pc.session != nil && pc.session.ID != "" && pc.session.ID != heldSessionID {
		releaseResolvedLock := p.sessionLocks.Acquire("session:" + pc.session.ID)
		defer releaseResolvedLock()
	}

	// Stage 5-6: message storage + turn creation, in one transaction.
	if err := p.stageMessageStorage(ctx, pc); err != nil {
		return nil, err
	}
	ctx = attachTurn(ctx, pc)
	// The turn id now exists (stage 6). Register the run's cancel under it so a barge-in or an
	// operator stop can cancel THIS turn by id. Registration waits for a non-empty turn id: a
	// pre-turn abort has nothing to cancel and an empty-key entry would be un-clearable junk.
	if pc.turnID != "" && p.inflight.Canceller != nil && pc.cancelRun != nil {
		pc.cancelToken, _ = p.inflight.Canceller.Register(pc.turnID, pc.cancelRun)
	}

	// Stage 7 + 7.5: decomposition gate + task synthesis.
	p.stageDecomposition(ctx, pc)

	// Stage 8 + 8.5: authority + memory retrieval.
	p.stageAuthority(ctx, pc)
	p.recordMessageAuthority(ctx, pc)
	p.stageMemoryRetrieval(ctx, pc)

	// Stage 9: delegated execution (may return early).
	if out, err := p.stageDelegation(ctx, pc); out != nil || err != nil {
		return out, err
	}

	// Stage 10-11.5: skill-first, scheduler/tool/filesystem direct mutations,
	// shortcut — any of which may finalize the turn early.
	if out, err, done := p.runDirectStages(ctx, pc); done {
		// Durable-history guarantee (single seam): a direct stage that finalizes the
		// turn early bypasses finalizeStandardResponse, so the assistant reply must
		// be persisted here. Without this, a reply shown to the user (e.g. a direct
		// filesystem count) is dropped from session_messages, leaving a hole in
		// conversation history that later turns reconstruct from incorrectly. This
		// invariant was previously duplicated across a few direct stages and silently
		// missing from the rest.
		p.persistDirectStageReply(ctx, pc, out, err)
		return out, err
	}

	// Stage 11.6: tool pruning (query-time semantic ranking + budget).
	p.stageToolPruning(ctx, pc)

	// Stage 11.65: hippocampus summary (database surface ambient note).
	p.stageHippocampusSummary(ctx, pc)

	// Stage 11.75: prepare inference context.
	p.stagePrepareInference(ctx, pc)

	// Stage 12: inference.
	outcome, err = p.stageInference(ctx, pc)
	if err != nil {
		return nil, err
	}

	// Stage 12.5: post-inference (cache store, empty guard, trace, task complete).
	p.stagePostInference(ctx, pc, outcome)
	p.annotateModelShiftNotice(ctx, outcome, pc.session.ID, pc.turnID)

	p.notifyPipelineCompletion(pc, outcome)
	return outcome, nil
}

// persistDirectStageReply records a direct-stage assistant reply in durable
// history. Direct stages return early (before finalizeStandardResponse), so this
// is the single seam that guarantees every user-visible direct reply is written
// to session_messages. A stage that errored has no reply to record; routing of
// terminal failures is handled separately. persistDirectAssistantMessage already
// no-ops on empty content.
func (p *Pipeline) persistDirectStageReply(ctx context.Context, pc *pipelineContext, out *Outcome, err error) {
	if err != nil || out == nil || strings.TrimSpace(out.Content) == "" {
		return
	}
	topicTag := p.deriveTopicTag(pc.session, out.Content)
	if _, perr := p.persistAssistantMessage(ctx, pc.session, out.Content, topicTag); perr != nil {
		p.recordAssistantPersistFailed(ctx, pc.dr, pc.session, out.Content, perr)
		return
	}
	pc.session.AddAssistantMessageWithTopic(out.Content, nil, topicTag)
}

// runDirectStages runs the skill-first and direct-mutation stages plus the
// shortcut stage, any of which may finalize the turn early. done=true means the
// caller should return (out, err) immediately. Extracted verbatim from Run
// (~120-line function cap).
func (p *Pipeline) runDirectStages(ctx context.Context, pc *pipelineContext) (*Outcome, error, bool) {
	// ONE gate over every short-circuit stage. These reach persistence, the scheduler and the
	// filesystem WITHOUT traversing the policy engine that governs the model's tool calls, so
	// the authority rule is applied here against each stage's declared effect risk. See
	// direct_stage_authority.go for why this is a table rather than a check inside the one
	// stage a premortem happened to find.
	readOnlySurface := pc.input.ReadOnlyToolSurface || (pc.session != nil && pc.session.ReadOnlyToolSurface())
	for _, stage := range directStages() {
		if decision := evaluateDirectStage(&pc.secClaim, stage.risk, readOnlySurface); decision.Denied() {
			// Skip rather than refuse: a stage that does not match its trigger returns
			// (nil, nil) and the turn falls through to the model path, which then applies
			// the SAME rule at loop_dispatch and produces a proper, explained denial. An
			// unauthorized sender therefore gets the governed answer, not a second refusal
			// vocabulary invented here.
			log.Debug().
				Str("stage", stage.name).
				Str("rule", decision.Rule).
				Str("reason", decision.Reason).
				Str("authority", pc.secClaim.Authority.String()).
				Bool("instruction_refused", pc.secClaim.InstructionRefused()).
				Bool("read_only_surface", readOnlySurface).
				Msg("direct stage skipped by shared security policy")
			continue
		}
		if out, err := stage.fn(p, ctx, pc); out != nil || err != nil {
			return out, err, true
		}
	}
	return nil, nil, false
}

// notifyPipelineCompletion logs the completion line and emits the
// model-shift/stream-end/agent-idle dashboard notifications. Extracted verbatim
// from Run (~120-line function cap).
func (p *Pipeline) notifyPipelineCompletion(pc *pipelineContext, outcome *Outcome) {
	log.Info().Str("session", pc.session.ID).Str("llm", outcome.Model).Str("model", outcome.Model).Int("tokens_out", outcome.TokensOut).Int64("duration_ms", time.Since(pc.start).Milliseconds()).Msg("pipeline completed")
	if outcome.ModelShiftFrom != "" {
		p.dashNotify("model_shift", map[string]any{
			"session_id": pc.session.ID,
			"turn_id":    pc.turnID,
			"from":       outcome.ModelShiftFrom,
			"to":         outcome.ModelShiftTo,
			"degraded":   outcome.ModelShiftDegraded,
			"warning":    outcome.ModelShiftWarning,
		})
	}
	p.dashNotify("stream_end", map[string]any{
		"session_id": pc.session.ID, "model": outcome.Model,
		"tokens_in": outcome.TokensIn, "tokens_out": outcome.TokensOut,
	})
	p.dashNotify("agent_idle", map[string]string{"agent_id": pc.input.AgentID})
}

func (p *Pipeline) acquireSessionSerializationLock(ctx context.Context, cfg Config, input Input) (string, func()) {
	key := pipelineSessionSerializationKey(cfg, input)
	if key == "" {
		return "", func() {}
	}
	start := time.Now()
	releasePrimary := p.sessionLocks.Acquire(key)
	// Recorded on every turn, waited or not, so a skipped lock and an uncontended lock are told
	// apart in the log: the missing lock on chat turns was invisible because nothing logged it.
	log.Info().Str("lock_scope", strings.SplitN(key, ":", 2)[0]).Int64("waited_ms", time.Since(start).Milliseconds()).
		Msg("session lock taken: turns of one session run one at a time")

	if cfg.SessionResolution == SessionFromBody {
		return strings.TrimSpace(input.SessionID), releasePrimary
	}
	if cfg.SessionResolution == SessionFromChannel && p.store != nil {
		scope := fmt.Sprintf("%s:%s", input.Platform, input.ChatID)
		sessionID, err := p.store.FindActiveSessionIDByScope(ctx, input.AgentID, scope)
		if err == nil && sessionID != "" {
			// Lock ordering invariant: channel:* always precedes session:*. Acquiring the canonical
			// session:<id> lock here before stageSessionResolution prevents a channel turn and an
			// API turn targeting the same session_id from running concurrently against the same
			// session history and local model slot.
			sessStart := time.Now()
			releaseSession := p.sessionLocks.Acquire("session:" + sessionID)
			log.Info().Str("lock_scope", "session").Int64("waited_ms", time.Since(sessStart).Milliseconds()).
				Msg("session lock taken: channel turn serialized with canonical session id")
			return sessionID, func() {
				releaseSession()
				releasePrimary()
			}
		}
	}
	return "", releasePrimary
}

func pipelineSessionSerializationKey(cfg Config, input Input) string {
	switch cfg.SessionResolution {
	case SessionFromChannel:
		// AgentID may be empty: the chat channels send none, and session resolution then finds
		// the session by an empty agent_id. Requiring it here skipped the lock for every chat turn, so
		// two messages 10 s apart ran two concurrent pipelines in one session.
		if strings.TrimSpace(input.Platform) == "" ||
			strings.TrimSpace(input.ChatID) == "" {
			return ""
		}
		return "channel:" + input.AgentID + ":" + input.Platform + ":" + input.ChatID
	case SessionFromBody:
		if strings.TrimSpace(input.SessionID) == "" {
			return ""
		}
		return "session:" + input.SessionID
	default:
		return ""
	}
}

// withPresetToolSurface applies the preset's tool-surface limit to one turn's input.
// A preset can only narrow the tool surface, never widen what the caller asked for.
func withPresetToolSurface(cfg Config, input Input) Input {
	input.ReadOnlyToolSurface = input.ReadOnlyToolSurface || cfg.ReadOnlyToolSurface
	return input
}
