// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"errors"
	"strings"

	"kopos/internal/core"
	"kopos/internal/llm"

	"github.com/rs/zerolog/log"
)

func (l *Loop) think(ctx context.Context, session *Session) (Action, error) {
	l.mu.Lock()
	prevState := l.state
	// Only increment turnCount on actual transitions TO thinking state,
	// not on every think() call — prevents 2-3x inflation (#41).
	if prevState == StateThinking || prevState == StateReflecting {
		l.turnCount++
	}
	turn := l.turnCount
	maxTurns := l.effectiveMaxTurnsLocked()
	l.mu.Unlock()

	// Hard max turn enforcement (#42): return error instead of just logging. The ceiling is not
	// enforced blindly -- turnCeilingReached first offers the operator a continuation, so a
	// nearly-finished workflow is not thrown away for want of a few more turns.
	if l.turnCeilingReached(ctx, session, turn, maxTurns, "think") {
		return ActionFinish, errMaxTurnsAt(maxTurns)
	}

	// Build context-aware request (continuation trailing-overlay layering
	// is documented on buildThinkRequest).
	req := l.buildThinkRequest(ctx, session)
	l.compactRequestBeforeCall(ctx, session, turn, req)
	logThinkRequest(turn, session, req)
	l.recordPromptInventory(ctx, req)
	l.recordPromptPrefix(ctx, req)

	resp, err := l.llm.Complete(ctx, req)
	if err != nil && errors.Is(err, core.ErrContextCapacity) {
		if compacted, beforeTok, afterTok := compactRequestOnOverflow(req.Messages); compacted != nil {
			log.Warn().
				Str("event", "context_overflow_compacted_retry").
				Str("session", session.ID).
				Int("turn", turn).
				Int("before_tokens", beforeTok).
				Int("after_tokens", afterTok).
				Msg("context window overflow; retrying once with compacted history")
			req.Messages = compacted
			invalidatePromptLedger(session.ID)
			resp, err = l.llm.Complete(ctx, req)
		}
	}
	if err != nil {
		return ActionFinish, core.WrapError(core.ErrLLM, "thinking failed", err)
	}
	if resp != nil && resp.Usage.InputTokens > 0 && l.context != nil {
		l.context.RecordMeasuredPrompt(req, resp.Usage.InputTokens)
	}

	// Sanitize model output: HMAC boundary verification + L4 injection scan.
	// Matches Rust's sanitize_model_output pipeline.
	resp.Content = SanitizeModelOutput(resp.Content, l.config.BoundarySecret, l.injection)
	l.recordTextRecoveredToolCalls(ctx, resp)

	// Ref-space shaping 2B: if the primary decode emitted a browser actuation on a ref that is not in the
	// live read set (a fabrication the native decoder produced by ignoring the 2A ref enum), re-ground it
	// through the ref-constrained decode before anything else acts on it. Runs first so the no-tool
	// backstop sees the already-grounded (or dropped) call.
	l.enforceGroundedActuationRef(ctx, req, resp)
	// Narrate-stop perseverance: mid-web-workflow a no-tool-call turn is often the model narrating
	// its next action instead of emitting it ("Next, I will fill in Full Name...") and finalizing at
	// the form. This used to need a web-actuation flag threaded in here, because the phrase-based
	// router only qualified promissory drafts on turns it could classify as direct execution. The
	// answer judge asks whether the draft answers THIS request, which covers narration on any turn,
	// so the flag has no work left to do and is gone rather than left inert.
	draftInadequate, adequacyBasis := draftRouterGate(session, resp.Content)
	l.applyLittleLambBackstop(ctx, req, resp, draftInadequate, adequacyBasis)

	route := routeForInferenceOutcome(req.Model, resp.Provider, resp.Model)
	logThinkResponse(turn, session, route, resp)

	// A finish_reason=length overrun with NO answer (typically a thinking model that spent
	// the window on reasoning_content) must be handled as a budget overrun BEFORE the
	// no-progress detector, or the empty pass is mistaken for churn (#32).
	if handled, action := l.handleLengthTruncation(ctx, session, route, req, resp); handled {
		return action, nil
	}

	// placeholderOnly is the degenerate case: a response that produced literally nothing.
	//
	// nonTerminalFiller is the one that matters -- a response that ADVANCED NOTHING. It was decided
	// by the answer judge, one model round trip per think turn; the judge is deleted, so the test is
	// deterministic again: no tool call, no CONTINUE_EXECUTION and no text advanced nothing. Prose
	// the model produced is its answer and stands. Shaping, not post-hoc policing, is what keeps a
	// draft substantive (all-in-on-shaping).
	//
	// An explicit CONTINUE_EXECUTION is excluded: the model asking for another execution pass has
	// advanced the turn by saying so, and it is not offering that text as an answer.
	//
	// replayEcho also advanced nothing: the model wrote the engine's own tool-history replay grammar
	// (llm.IsProviderReplayTranscript) instead of making the call it describes. It is not an answer
	// (turn 054fe3b7 shipped one to a user), so it is not persisted; it is recorded and retried, and
	// the same-route detector below bounds the retries.
	continuesExecution, _ := detectContinueExecution(resp.Content)
	placeholderOnly := len(resp.ToolCalls) == 0 && strings.TrimSpace(resp.Content) == ""
	replayEcho := len(resp.ToolCalls) == 0 && llm.IsProviderReplayTranscript(resp.Content)
	nonTerminalFiller := (placeholderOnly || replayEcho) && !continuesExecution
	if replayEcho {
		l.recordDraftRejectedAsAnswer(ctx, session, turn, resp.Content, dispositionRetriedReplayTranscript)
	}
	toolResultsSeen := toolResultCount(session)
	if l.detectSameRouteNoProgress(ctx, route, resp, nonTerminalFiller, toolResultsSeen) {
		// F-A5: before giving up, try to ADVANCE off this dead route to a fallback.
		// Terminate when the route is already excluded and still churning, or when the
		// router reports no other route (CC-1: a sole route has nowhere to fail over to).
		if l.advanceOffChurningRoute(ctx, req, route) {
			return ActionThink, nil
		}
		return l.terminateSameRouteNoProgress(ctx, session, route, resp, placeholderOnly, nonTerminalFiller, toolResultsSeen), nil
	}
	if nonTerminalFiller {
		log.Warn().
			Str("session", session.ID).
			Int("turn", turn).
			Int("tool_calls", len(resp.ToolCalls)).
			Str("finish_reason", resp.FinishReason).
			Msg("suppressing non-terminal filler assistant content")
	}

	// Tool-call turns still need an assistant message in history for call correlation. Whatever
	// the model narrated alongside the call is kept: the turn is not terminating here, so this
	// content is not a candidate answer.
	if len(resp.ToolCalls) > 0 {
		session.AddAssistantMessageWithReasoning(scrubControlSentinels(resp.Content), resp.ReasoningContent, resp.ToolCalls, "think")
		return ActionAct, nil
	}

	// CONTINUE_EXECUTION is a model-EMITTED control sentinel (semantic, NOT a phrase heuristic): the
	// model explicitly asks for another execution pass. Post-tool finalization now happens in think
	// (the model chains with tools live), so this control — previously handled only in the reflect
	// phase — must be honored here too, or the model's explicit "keep going" is dropped and the turn
	// finalizes prematurely. Distinct from the removed isPromissoryAssistantContent phrase-matcher:
	// this fires only on an explicit sentinel the model itself emits.
	if taken, remainder := detectContinueExecution(resp.Content); taken {
		artifact := session.BuildContinuationArtifact(remainder, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		return ActionThink, nil
	}

	// No tool calls: the model has stopped acting. A NON-EMPTY answer is the model's grounded final
	// response — it had tools live and CHOSE to answer rather than chain, and it already passed the
	// structured required-evidence gate above — so finalize it directly: no redundant second inference,
	// no answer drift from re-synthesizing a good answer. Only an EMPTY answer that has tool evidence to
	// synthesize is handed to the reflect FINALIZER, whose tools-disabled LLM synthesis is a grounded
	// answer for the weak-model empty
	// case. This is a code-forced refinement of the design vote's "reflect-as-finalizer" (which would
	// re-infer EVERY no-tool turn, doubling inference and risking drift); see .swarm/bus/escalations.md.
	if strings.TrimSpace(resp.Content) == "" && toolResultsSeen > 0 {
		return ActionReflect, nil
	}
	// A reply that advanced nothing (empty, or a replay echo) has no answer to finalize. An empty one
	// with tool evidence went to reflect above; everything else thinks again. detectSameRouteNoProgress (above) bounds this:
	// at MaxSameRouteNoProgress it advances off the route or terminates the turn.
	if nonTerminalFiller {
		return ActionThink, nil
	}

	// Defensive scrub: the line-aware detectContinueExecution lives in the reflect phase, not here.
	// If the model nevertheless emits the sentinel during a normal think turn (e.g. a regression in
	// prompt shaping), scrubControlSentinels strips it before persistence so the literal control
	// token never reaches user-visible chat (R-AGENT-198).
	session.AddAssistantMessageWithPhase(scrubControlSentinels(resp.Content), nil, "think")
	return ActionFinish, nil
}

const maxPreCallCompactionPasses = 8

// compactRequestBeforeCall enforces the calibrated input budget and context-window
// output reserve BEFORE calling the provider, and compacts any retry scheduled after
// a finish_reason=length truncation so the same oversized prompt is never resent (KOP-498).
func (l *Loop) compactRequestBeforeCall(ctx context.Context, session *Session, turn int, req *llm.Request) {
	if req == nil || l.context == nil {
		return
	}
	l.mu.Lock()
	forceCompact := l.compactNextThink
	truncTok := l.lastTruncatedPromptTok
	l.compactNextThink = false
	l.lastTruncatedPromptTok = 0
	l.mu.Unlock()

	maxAllowed := l.context.MaxAllowedPromptTokens()
	predictedBefore := l.context.PredictedPromptTokens(req)
	estBefore := l.context.estimateRequestTokens(req.Messages, req.Tools)
	needCompact := func() bool {
		if forceCompact && (truncTok <= 0 || l.context.estimateRequestTokens(req.Messages, req.Tools) >= truncTok) {
			return true
		}
		return maxAllowed > 0 && l.context.PredictedPromptTokens(req) > maxAllowed
	}
	if !needCompact() {
		return
	}

	passes := 0
	for passes < maxPreCallCompactionPasses && needCompact() {
		compacted, beforeTok, afterTok := compactRequestOnOverflow(req.Messages)
		if compacted == nil || afterTok >= beforeTok {
			break
		}
		req.Messages = compacted
		passes++
		if forceCompact && truncTok <= 0 {
			forceCompact = false
		}
	}
	if passes == 0 {
		return
	}
	if session != nil {
		invalidatePromptLedger(session.ID)
	}
	predictedAfter := l.context.PredictedPromptTokens(req)
	estAfter := l.context.estimateRequestTokens(req.Messages, req.Tools)
	log.Warn().
		Str("event", "pre_call_prompt_compacted").
		Str("session", session.ID).
		Int("turn", turn).
		Int("before_tokens", estBefore).
		Int("after_tokens", estAfter).
		Int("predicted_before", predictedBefore).
		Int("predicted_after", predictedAfter).
		Int("max_allowed", maxAllowed).
		Int("passes", passes).
		Msg("compacted prompt before LLM call to stay within input budget and output reserve")
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("pre_call_prompt_compacted", "warning",
			"compacted prompt before LLM call to honor input budget and output reserve",
			"Reduced prompt history/tool results before inference because the calibrated prompt size exceeded input_budget or model_context_window - reserved_output, or followed a length truncation.",
			map[string]any{
				"before_tokens":    estBefore,
				"after_tokens":     estAfter,
				"predicted_before": predictedBefore,
				"predicted_after":  predictedAfter,
				"max_allowed":      maxAllowed,
				"passes":           passes,
			})
	}
}

// compactRequestOnOverflow aggressively compacts history messages in a copy of msgs
// when the provider rejects a turn with core.ErrContextCapacity (KOP-298).
// Always preserves system messages and the latest user turn. Returns nil when
// nothing could be reduced.
func compactRequestOnOverflow(msgs []llm.Message) ([]llm.Message, int, int) {
	if len(msgs) <= 2 {
		return nil, 0, 0
	}
	estimateAll := func(ms []llm.Message) int {
		total := 0
		for _, m := range ms {
			total += 4 + llm.EstimateTokens(m.Content)
		}
		return total
	}
	before := estimateAll(msgs)
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)

	// Pass 1: compress older assistant history prose aggressively.
	CompressContextMessages(out, 0.35)
	after := estimateAll(out)
	if after < before {
		return out, before, after
	}

	// Pass 2: if assistant compression did not shrink (e.g. long older user/tool turns),
	// drop the oldest half of non-system messages before the latest user message.
	lastUser := lastUserMessageIndex(out)
	if trimmed := dropOldestPreUserMessages(out, lastUser); trimmed != nil {
		if after = estimateAll(trimmed); after < before {
			return trimmed, before, after
		}
	}

	// Pass 3 (KOP-488): on a single-turn tool loop there is no prior history before
	// lastUser, so Pass 2 has nothing to drop. Compact current-turn tool results
	// (stubbing older results first and preserving the newest) so the retry fits
	// inside n_ctx instead of failing with HTTP 400 exceed_context_size_error.
	if compacted := compactCurrentTurnToolResults(out, lastUser); compacted != nil {
		if after = estimateAll(compacted); after < before {
			return compacted, before, after
		}
	}
	return nil, before, before
}

func lastUserMessageIndex(msgs []llm.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return i
		}
	}
	return -1
}

func dropOldestPreUserMessages(out []llm.Message, lastUser int) []llm.Message {
	if lastUser <= 1 {
		return nil
	}
	var nonSysIdx []int
	for i := 0; i < lastUser; i++ {
		if out[i].Role != "system" {
			nonSysIdx = append(nonSysIdx, i)
		}
	}
	if len(nonSysIdx) == 0 {
		return nil
	}
	dropCount := max(len(nonSysIdx)/2, 1)
	dropSet := make(map[int]bool, dropCount)
	for _, idx := range nonSysIdx[:dropCount] {
		dropSet[idx] = true
	}
	trimmed := make([]llm.Message, 0, len(out)-dropCount)
	for i, m := range out {
		if !dropSet[i] {
			trimmed = append(trimmed, m)
		}
	}
	return trimmed
}

const overflowCompactedToolStub = "[tool output compacted due to context window limit]"

func compactCurrentTurnToolResults(out []llm.Message, lastUser int) []llm.Message {
	start := max(lastUser+1, 0)
	var toolIdxs []int
	for i := start; i < len(out); i++ {
		if out[i].Role == "tool" && len(out[i].Content) > len(overflowCompactedToolStub) {
			toolIdxs = append(toolIdxs, i)
		}
	}
	if len(toolIdxs) == 0 {
		return nil
	}
	compacted := make([]llm.Message, len(out))
	copy(compacted, out)
	// Stub all older current-turn tool results first, keeping the newest intact.
	if len(toolIdxs) > 1 {
		for _, idx := range toolIdxs[:len(toolIdxs)-1] {
			compacted[idx].Content = overflowCompactedToolStub
		}
		return compacted
	}
	// Only one oversized tool result: keep its head (half its runes) so the retry fits.
	idx := toolIdxs[0]
	runes := []rune(compacted[idx].Content)
	half := max(len(runes)/2, 1)
	compacted[idx].Content = string(runes[:half]) + "\n" + overflowCompactedToolStub
	return compacted
}

// buildThinkRequest constructs the think-phase LLM request, layering a
// continuation brief as a trailing system overlay when present and applying
// the artifact-write phase constraint.
//
// Working-memory / trailing-overlay: when a continuation artifact is present,
// we layer the continuation brief as a TRAILING SYSTEM OVERLAY on top
// of the full session history rather than replacing history with a
// synthetic 2-message scaffold. Previously the continuation path
// called BuildRequestWithMessages(session, continuation.Messages()),
// which dropped every prior user/assistant/tool turn for the
// duration of the continuation think — the model lost the original
// user task and was answering a synthetic re-extraction of it
// instead of the real conversation.
//
// Architecture-rule anchor: docs/architecture-rules-diagrams.md
// §6.7 "ReAct Reflection Memory Layering". TOTOF / continuation are
// a tighter action-request lens layered on top of conversation
// memory, never a replacement.
func (l *Loop) buildThinkRequest(ctx context.Context, session *Session) *llm.Request {
	continuation := session.ConsumeContinuationArtifact()
	var overlay []string
	if continuation != nil {
		// RenderOverlay already carries the continuation instruction under its own heading; adding
		// it here again sent the same text twice on every continuation think.
		overlay = append(overlay, continuation.RenderOverlay())
	}
	// Instruction anti-fade: layer compact reminder at the trailing overlay on long turns
	// (turnCount >= 8, every 4 iterations) instead of mutating session history mid-turn so
	// the KV-cache prompt prefix stays append-only.
	if l.turnCount >= 8 && l.turnCount%4 == 0 {
		overlay = append(overlay, instructionReminderText)
	}
	var req *llm.Request
	if len(overlay) > 0 {
		req = l.context.BuildRequestWithTrailingSystemOverlay(session, overlay)
	} else {
		req = l.context.BuildRequest(session)
	}
	applyRequestControlsFromContext(ctx, req)
	// Shape the browser actuation ref space at generation: constrain each browser actuation tool's
	// `ref` parameter to the live ref set from the latest read (and drop the selector), so a fabricated
	// ref cannot be formed by a schema-honoring decoder rather than being caught after the fact. No-op
	// when there is no browser or no read has run since the last navigation.
	if l.browser != nil {
		refs := l.browser.CurrentRefs()
		recordTurnSurfaceSchemaMutation(llm.InferenceObserverFromContext(ctx), "browser_ref_enum",
			constrainBrowserRefsToLiveSet(req.Tools, refs), len(refs),
			len(session.FrozenToolNames()) > 0)
	}
	// F-A5: carry any routes this turn has excluded after a no-progress churn so the
	// selector advances to a fallback instead of re-churning the dead route.
	l.mu.Lock()
	for r := range l.avoidedRoutes {
		req.AvoidRoutes = append(req.AvoidRoutes, r)
	}
	l.mu.Unlock()
	l.applyTurnSurfacePhase(ctx, session, req, "artifact_write_phase",
		"narrowed the surface to artifact-write tools and steered the turn to write the artifact",
		"The turn owed artifact_write proof and had not produced it, so the framework narrowed the offered tools to the artifact-write tools and instructed the model to call one rather than close the turn with prose.",
		func() (string, bool, string) { return constrainRequestToolsForArtifactWritePhase(session, req) })
	l.applyTurnSurfacePhase(ctx, session, req, "memory_action_phase",
		"pinned recall_memory and steered the turn to read memory before answering",
		"The turn required memory-read evidence but had not yet called recall_memory, so the framework pinned that tool into the request and instructed the model to read memory rather than describe its contents from assumption.",
		func() (string, bool, string) {
			return constrainRequestToolsForMemoryActionPhase(session, req, l.tools)
		})
	l.applyTurnSurfacePhase(ctx, session, req, "delegation_phase",
		"pinned orchestrate-subagents and steered the turn to delegate",
		"The turn required delegation evidence but had not yet invoked orchestrate-subagents, so the framework pinned that tool into the request and instructed the model to invoke it rather than narrate or do the work itself.",
		func() (string, bool, string) {
			return constrainRequestToolsForDelegationPhase(session, req, l.tools)
		})
	return req
}

// applyTurnSurfacePhase runs one mid-turn shaping phase, appends its directive when it
// shaped the turn, and records WHAT THE PHASE DID TO THE RENDERED TOOL PREFIX.
//
// WHY the recording (KOP-419). These phases run per ReAct think pass, AFTER BuildRequest
// has assembled the frozen tool prefix, so a phase that changes req.Tools changes the
// rendered system block and clears the llama.cpp KV cache. That costs a full re-prefill,
// measured at about 44s for 5.8k tokens on the test host. Until now the change was
// invisible: the artifact-write phase recorded nothing at all, and the other two recorded
// that they had shaped the turn without saying whether the surface moved. An unattributable
// 44s in an A/B latency readout is exactly the noise this instrumentation exists to remove.
//
// The surface-gap case is the other half. A phase that cannot find a tool of the class the
// turn owes now reports it instead of silently doing nothing, so "the persona set is missing
// the write tool" is a fact in the record rather than a turn that ends in unexplained prose.
func (l *Loop) applyTurnSurfacePhase(ctx context.Context, session *Session, req *llm.Request, site, shapedSummary, shapedDetail string, phase func() (string, bool, string)) {
	before := len(req.Tools)
	instruction, constrained, surfaceGap := phase()
	if constrained {
		req.Messages = append(req.Messages, llm.Message{Role: "system", Content: instruction})
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	frozen := len(session.FrozenToolNames()) > 0
	if constrained {
		obs.RecordEvent(site+"_shaped", "info", shapedSummary, shapedDetail,
			map[string]any{"source": site})
	}
	recordTurnSurfaceMutation(obs, site, turnSurfaceScopeRequest, before, len(req.Tools), frozen)
	if surfaceGap != "" {
		obs.RecordEvent("turn_surface_gap", "warn",
			"the turn owes an action no offered tool can perform",
			"Recorded that this turn required evidence of an operation class, and no tool on the offered surface belongs to that class. The framework did not shape the turn, because a directive to call a tool the model cannot see produces narration instead of a call. On a frozen persona surface the cause is the tool set configured in OS.toml; on a ranked surface it is the pruner.",
			map[string]any{
				"source":          site,
				"operation_class": surfaceGap,
				"frozen":          frozen,
				"tools_offered":   before,
			})
	}
}

// alternateRouteChecker is implemented by *llm.Service. It reports whether a request
// like req, with route avoided, would reach a different registered route.
type alternateRouteChecker interface {
	HasAlternateRoute(req *llm.Request, route string) bool
}

// advanceOffChurningRoute excludes a no-progress route for the rest of the turn so the
// next inference routes to a fallback (F-A5). It returns false, and records nothing, when
// the route is already excluded or when no other route exists. The caller then
// terminates. A completer that cannot answer the question gets the same safe default:
// no advance. Without this check a one-route chain "advanced" onto the same model,
// because the router ignores an avoidance that would empty the chain (foundation RCA
// CC-1). The per-route no-progress streak is reset so the fallback route gets a fresh
// budget; MaxLoopDuration/MaxTurns still cap the turn.
func (l *Loop) advanceOffChurningRoute(ctx context.Context, req *llm.Request, route string) bool {
	checker, ok := l.llm.(alternateRouteChecker)
	if !ok || !checker.HasAlternateRoute(req, route) {
		return false
	}
	l.mu.Lock()
	if l.avoidedRoutes[route] {
		l.mu.Unlock()
		return false
	}
	if l.avoidedRoutes == nil {
		l.avoidedRoutes = map[string]bool{}
	}
	l.avoidedRoutes[route] = true
	l.lastNoProgress = recentInferenceOutcome{} // fresh streak for the fallback route
	l.mu.Unlock()
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("route_advanced_on_churn", "info",
			"advanced off a no-progress route to a fallback",
			"The route kept producing no-progress responses (same-route churn), so the framework excluded it for the rest of the turn and routed the next inference to a fallback instead of terminating.",
			map[string]any{"avoided_route": route})
	}
	return true
}

// terminateSameRouteNoProgress records the termination event and finalizes the
// loop when the same route keeps producing no-progress responses. It returns
// the Action the think phase should yield.
func (l *Loop) terminateSameRouteNoProgress(ctx context.Context, session *Session, route string, resp *llm.Response, placeholderOnly, nonTerminalFiller bool, toolResultsSeen int) Action {
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("loop_terminated", "error",
			"terminated same-route no-progress churn",
			"The framework stopped repeated same-route responses because they were not making progress.",
			map[string]any{
				"reason_code":       "same_route_no_progress",
				"route":             route,
				"response_skeleton": responseSkeleton(resp.Content, placeholderOnly),
				"tool_results_seen": toolResultsSeen,
				"repeat_threshold":  max(1, l.config.MaxSameRouteNoProgress),
			},
		)
		obs.SetSummaryField("primary_diagnosis", "same_route_no_progress_churn")
	}
	l.terminate("loop terminated: same-route no-progress churn")
	if nonTerminalFiller {
		return ActionFinish
	}
	session.AddAssistantMessageWithPhase(scrubControlSentinels(resp.Content), nil, "think")
	return ActionFinish
}

const (
	// maxLengthTruncationRetries bounds the answerless finish_reason=length recovery to a
	// SINGLE forced-conclusion continuation per turn: if the model overruns its budget
	// again after being told to answer directly, retrying only burns the serial slot.
	maxLengthTruncationRetries = 1
	// lengthTruncationContinuation forces a direct answer with fresh budget after an
	// answerless length overrun (typically a thinking model that spent the window reasoning).
	lengthTruncationContinuation = "Your previous response was cut off before you produced an answer because it exceeded the generation budget. Answer the user's request now, directly and concisely, with no preamble and no extended reasoning."
)

// handleLengthTruncation intercepts a generation that stopped on finish_reason=length with
// NO usable answer — a budget overrun, classically a thinking model that spent its whole
// window on reasoning_content (the observed ~62s empty pass). Left alone that empty pass is
// mistaken for no-progress churn (#32) or placeholder filler. Instead: record it distinctly
// (Rule 14), do ONE bounded continuation forcing a direct answer, and if it overruns again
// terminate honestly (finalizeContent presents the fallback) rather than churn or fabricate.
// Returns handled=false for the normal paths (a non-empty truncated answer, a truncated tool
// call, or any non-length finish) so this only nets the answerless overrun.
func (l *Loop) handleLengthTruncation(ctx context.Context, session *Session, route string, req *llm.Request, resp *llm.Response) (bool, Action) {
	if resp == nil || resp.FinishReason != llm.FinishReasonLength {
		return false, ActionNoOp
	}
	if strings.TrimSpace(resp.Content) != "" || len(resp.ToolCalls) > 0 {
		return false, ActionNoOp
	}
	l.mu.Lock()
	l.lengthRetries++
	retries := l.lengthRetries
	l.mu.Unlock()

	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("length_truncation_no_answer", "warning",
			"generation hit the token budget before producing an answer",
			"The model stopped on finish_reason=length with empty content: it spent its generation budget (typically a thinking model's reasoning_content) without reaching an answer. Handled as a budget overrun, not no-progress churn.",
			map[string]any{"route": route, "retry": retries})
	}

	if retries > maxLengthTruncationRetries {
		// Forced a conclusion once and it still overran: terminate honestly instead of
		// looping. finalizeContent presents the honest no-answer fallback.
		l.terminate("loop terminated: generation truncated before an answer")
		return true, ActionFinish
	}
	// Compact before retrying so the continuation never resends the same oversized prompt (KOP-498).
	promptEst := 0
	if req != nil && l.context != nil {
		promptEst = l.context.estimateRequestTokens(req.Messages, req.Tools)
	}
	l.mu.Lock()
	l.compactNextThink = true
	l.lastTruncatedPromptTok = promptEst
	l.mu.Unlock()
	if session != nil {
		invalidatePromptLedger(session.ID)
	}
	// One bounded continuation forcing a direct, concise answer with fresh budget.
	artifact := session.BuildContinuationArtifact(lengthTruncationContinuation, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	return true, ActionThink
}
