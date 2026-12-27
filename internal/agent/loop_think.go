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
	if overBudget := l.compactRequestBeforeCall(ctx, session, turn, req); overBudget {
		l.terminate("loop terminated: prompt exceeds input budget after compaction")
		return ActionFinish, nil
	}
	logThinkRequest(turn, session, req)
	l.recordPromptInventory(ctx, req)
	l.recordRequestToolResultStubs(ctx, turn, req)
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
			l.recordRequestToolResultStubs(ctx, turn, req)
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
	placeholderOnly := len(resp.ToolCalls) == 0 && strings.TrimSpace(stripEmptyCodeFences(resp.Content)) == ""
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
		narration := scrubControlSentinels(resp.Content)
		session.AddAssistantMessageWithReasoning(narration, resp.ReasoningContent, resp.ToolCalls, "think")
		if fn := core.TurnProgressFromContext(ctx); fn != nil {
			status := strings.TrimSpace(narration)
			if status == "" && (llm.ModelHasSilentToolCalls(resp.Model) || llm.ModelHasSilentToolCalls(route)) {
				status = formatToolCallProgressStatus(resp.ToolCalls)
			}
			if status != "" {
				fn(ctx, turn, status)
			}
		}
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
	if strings.TrimSpace(stripEmptyCodeFences(resp.Content)) == "" && toolResultsSeen > 0 {
		return ActionReflect, nil
	}
	// A reply that advanced nothing (empty, empty code fence, or a replay echo) has no answer to finalize. An empty one
	// with tool evidence went to reflect above; everything else thinks again. detectSameRouteNoProgress (above) bounds this:
	// at MaxSameRouteNoProgress it advances off the route or terminates the turn.
	if nonTerminalFiller {
		return ActionThink, nil
	}

	// Defect 4 (#265): do not accept a promise-only reply ("I'll create ./disk_check.sh")
	// when the turn asked for an artifact and no matching write has occurred yet. Give
	// the model at most one continuation with the write tool on the surface.
	l.mu.Lock()
	canContinuePromise := !l.promiseContinuationUsed
	l.mu.Unlock()
	if canContinuePromise && isPromiseOnlyReply(resp.Content) {
		if target, needsArtifact := missingArtifactTarget(session); needsArtifact {
			l.mu.Lock()
			l.promiseContinuationUsed = true
			l.mu.Unlock()
			l.ensureWriteToolOnSurface(session)
			instruction := "You said you would create " + target + ". Create it now, or say plainly why you cannot."
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("promise_only_reply_continued", "warning",
					"continued turn after promise-only reply with no artifact write",
					"The model replied with a future-tense promise instead of writing the requested artifact, so the loop ran one continuation with the write tool available.",
					map[string]any{
						"reply_text":     resp.Content,
						"missing_action": "create " + target,
					})
			}
			artifact := session.BuildContinuationArtifact(resp.Content, instruction)
			session.SetContinuationArtifact(&artifact)
			return ActionThink, nil
		}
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
// Returns true when the request STILL exceeds max_allowed after all compaction passes
// so the caller stops the loop instead of sending an over-budget request (#251).
func (l *Loop) compactRequestBeforeCall(ctx context.Context, session *Session, turn int, req *llm.Request) bool {
	if req == nil || l.context == nil {
		return false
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
	partsBefore := requestTokenBreakdown(l.context, req)
	needCompact := func() bool {
		if forceCompact && (truncTok <= 0 || l.context.estimateRequestTokens(req.Messages, req.Tools) >= truncTok) {
			return true
		}
		return maxAllowed > 0 && l.context.PredictedPromptTokens(req) > maxAllowed
	}
	if !needCompact() {
		return false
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
	predictedAfter := l.context.PredictedPromptTokens(req)
	estAfter := l.context.estimateRequestTokens(req.Messages, req.Tools)
	partsAfter := requestTokenBreakdown(l.context, req)
	stillOverBudget := maxAllowed > 0 && (estAfter > maxAllowed || (predictedAfter > maxAllowed && estAfter > maxAllowed/2))

	if passes > 0 {
		if session != nil {
			invalidatePromptLedger(session.ID)
		}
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
					"parts_before":     partsBefore,
					"parts_after":      partsAfter,
				})
		}
	}
	if stillOverBudget {
		log.Warn().
			Str("event", "pre_call_budget_exceeded").
			Str("session", session.ID).
			Int("turn", turn).
			Int("predicted_after", predictedAfter).
			Int("max_allowed", maxAllowed).
			Int("passes", passes).
			Msg("prompt still exceeds input budget after compaction; stopping loop for final reply")
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("pre_call_budget_exceeded", "error",
				"prompt exceeded input budget even after compaction",
				"Compaction could not bring the request within max_allowed, so the over-budget request was not sent.",
				map[string]any{
					"before_tokens":    estBefore,
					"after_tokens":     estAfter,
					"predicted_before": predictedBefore,
					"predicted_after":  predictedAfter,
					"max_allowed":      maxAllowed,
					"passes":           passes,
					"parts_before":     partsBefore,
					"parts_after":      partsAfter,
				})
		}
		return true
	}
	return false
}

// requestTokenBreakdown attributes estimated prompt tokens by request part so
// pre_call_prompt_compacted and pre_call_budget_exceeded show which band drove growth (#251).
func requestTokenBreakdown(cb *ContextBuilder, req *llm.Request) map[string]int {
	parts := map[string]int{
		"system":              0,
		"memory":              0,
		"tool_schemas":        0,
		"tool_results":        0,
		"assistant_text":      0,
		"assistant_reasoning": 0,
		"user":                0,
	}
	if cb == nil || req == nil {
		return parts
	}
	for _, m := range req.Messages {
		toks := cb.estimateTokens(m.Content)
		switch {
		case m.ContextKind == llm.ContextKindMemory:
			parts["memory"] += toks
		case m.Role == "system":
			parts["system"] += toks
		case m.Role == "tool":
			parts["tool_results"] += toks
		case m.Role == "assistant":
			parts["assistant_text"] += toks
			for _, tc := range m.ToolCalls {
				parts["assistant_text"] += cb.estimateTokens(tc.Function.Name) + cb.estimateTokens(tc.Function.Arguments)
			}
			if m.ReasoningContent != "" {
				parts["assistant_reasoning"] += cb.estimateTokens(m.ReasoningContent)
			}
		default:
			parts["user"] += toks
		}
	}
	if len(req.Tools) > 0 {
		parts["tool_schemas"] = cb.estimateRequestTokens(nil, req.Tools)
	}
	return parts
}

// compactRequestOnOverflow aggressively compacts history messages in a copy of msgs
// when the provider rejects a turn with core.ErrContextCapacity (KOP-298) or when
// pre-call budget enforcement needs to shrink the prompt (#251).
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
			if m.ReasoningContent != "" {
				total += llm.EstimateTokens(m.ReasoningContent)
			}
			for _, tc := range m.ToolCalls {
				total += llm.EstimateTokens(tc.Function.Name) + llm.EstimateTokens(tc.Function.Arguments)
			}
		}
		return total
	}
	before := estimateAll(msgs)
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)

	// Pass 0 (#251): strip assistant ReasoningContent first. Reasoning traces
	// can be thousands of tokens per call and are never required to answer from
	// recorded tool results.
	strippedReasoning := false
	for i := range out {
		if out[i].Role == "assistant" && out[i].ReasoningContent != "" {
			out[i].ReasoningContent = ""
			strippedReasoning = true
		}
	}
	if strippedReasoning {
		if after := estimateAll(out); after < before {
			return out, before, after
		}
	}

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

	// Pass 4 (#251): if the current turn still exceeds budget after stubbing tool
	// results (e.g. 20 small tool-call rounds), drop the oldest complete
	// (assistant + its tool results) round after lastUser while keeping at least
	// the newest round.
	if trimmed := dropOldestCurrentTurnToolRound(out, lastUser); trimmed != nil {
		if after = estimateAll(trimmed); after < before {
			return trimmed, before, after
		}
	}
	return nil, before, before
}

func dropOldestCurrentTurnToolRound(out []llm.Message, lastUser int) []llm.Message {
	start := max(lastUser+1, 0)
	var roundStarts []int
	for i := start; i < len(out); i++ {
		if out[i].Role == "assistant" {
			roundStarts = append(roundStarts, i)
		}
	}
	// Preserve at least the most recent assistant round.
	if len(roundStarts) <= 1 {
		return nil
	}
	dropFrom := roundStarts[0]
	dropTo := roundStarts[1]
	trimmed := make([]llm.Message, 0, len(out)-(dropTo-dropFrom))
	trimmed = append(trimmed, out[:dropFrom]...)
	trimmed = append(trimmed, out[dropTo:]...)
	return trimmed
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

func overflowToolStub(m llm.Message) string {
	if strings.TrimSpace(m.ToolCallID) != "" {
		return toolResultStub(m.Name, m.ToolCallID, m.ToolStatus, m.ToolFailed)
	}
	return overflowCompactedToolStub
}

func compactCurrentTurnToolResults(out []llm.Message, lastUser int) []llm.Message {
	start := max(lastUser+1, 0)
	var toolIdxs []int
	for i := start; i < len(out); i++ {
		if out[i].Role == "tool" && !isCompactedToolResultStub(out[i].Content) && len(out[i].Content) > len(overflowToolStub(out[i])) {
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
			compacted[idx].Content = overflowToolStub(compacted[idx])
		}
		return compacted
	}
	// Only one oversized tool result: strip any untrusted-content wrapper markers
	// (whose internal id= can be mistaken for a tool_call_id) before keeping the
	// head, and append the real tool_call_id stub so recall_memory resolves it (#269).
	idx := toolIdxs[0]
	stripped := strings.TrimSpace(untrustedEnvelopeStripRe.ReplaceAllString(compacted[idx].Content, ""))
	runes := []rune(stripped)
	half := max(len(runes)/2, 1)
	stub := overflowToolStub(compacted[idx])
	candidate := string(runes[:half]) + "\n" + stub
	if len(candidate) >= len(compacted[idx].Content) {
		candidate = stub
	}
	compacted[idx].Content = candidate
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
