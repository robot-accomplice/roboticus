// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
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
	logThinkRequest(turn, session, req)
	l.recordPromptInventory(ctx, req)

	resp, err := l.llm.Complete(ctx, req)
	if err != nil {
		return ActionFinish, core.WrapError(core.ErrLLM, "thinking failed", err)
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
	draftInadequate, adequacyBasis := draftRouterGate(ctx, l.judge(), session, lastUserContent(session), resp.Content)
	l.applyLittleLambBackstop(ctx, req, resp, draftInadequate, adequacyBasis)

	route := routeForInferenceOutcome(req.Model, resp.Provider, resp.Model)
	logThinkResponse(turn, session, route, resp)

	// A finish_reason=length overrun with NO answer (typically a thinking model that spent
	// the window on reasoning_content) must be handled as a budget overrun BEFORE the
	// no-progress detector, or the empty pass is mistaken for churn (#32).
	if handled, action := l.handleLengthTruncation(ctx, session, route, resp); handled {
		return action, nil
	}

	// placeholderOnly is the degenerate case: a response that produced literally nothing.
	//
	// nonTerminalFiller is the one that matters -- a response that ADVANCED NOTHING. Emptiness is
	// only its most obvious form. It used to be a list of placeholder strings ("[assistant
	// message]", "[agent]", ...), the same enumeration technique as the promissory-prefix matcher
	// removed alongside it, and it failed the same way: turn 054fe3b7 emitted the exact placeholder
	// the list knew about, wrapped in one line of prose, and the whole-string switch missed it.
	//
	// So the question is put to the answer judge instead: a draft that does not answer the request
	// advanced nothing, whatever it says, and a route that keeps producing such drafts is churning.
	// That churn is not hypothetical -- 054fe3b7 spent FOURTEEN inference attempts producing content
	// every time, none of it an answer, and the no-progress detector saw progress throughout.
	//
	// An explicit CONTINUE_EXECUTION is excluded: the model asking for another execution pass has
	// advanced the turn by saying so, and it is not offering that text as an answer.
	continuesExecution, _ := detectContinueExecution(resp.Content)
	placeholderOnly := len(resp.ToolCalls) == 0 && strings.TrimSpace(resp.Content) == ""
	nonTerminalFiller := len(resp.ToolCalls) == 0 && !continuesExecution &&
		!l.answerMayStand(ctx, session, resp.Content)
	// RETAIN HERE, where the verdict is COMPUTED, because the exits below are several and a draft
	// discarded at any of them is gone. Retention was first added at the draft-adjudication block
	// far below, and the anchor turn of the 2026-08-13 release soak (session 611c62e1, turn
	// 0e61bcd5) never reached it: the churn check immediately below fired first, returned
	// ActionFinish without committing the content, and finalizeContent -- holding nothing -- shipped
	// "I wasn't able to produce an answer". That turn was the one establishing the thread's anchor,
	// so continuity_topic_anchor then scored 0.0 grading the model's recall of something the
	// framework had prevented it from ever committing.
	//
	// rememberRejectedDraft is itself a no-op when the judge is independently routed, so this
	// records a candidate only in the case where the verdict is not evidence.
	if nonTerminalFiller {
		l.rememberRejectedDraft(resp.Content)
	}
	toolResultsSeen := toolResultCount(session)
	if l.detectSameRouteNoProgress(ctx, route, resp, nonTerminalFiller, toolResultsSeen) {
		// F-A5: before giving up, try to ADVANCE off this dead route to a fallback.
		// Terminate when the route is already excluded and still churning, or when the
		// router reports no other route (CC-1: a sole route has nowhere to fail over to).
		if l.advanceOffChurningRoute(ctx, req, route) {
			return ActionThink, nil
		}
		// A self-adjudicating judge's repeated rejection of a real draft is not churn. The
		// adjudication below owns that case: one recovery pass, then the draft finishes the
		// turn. Before CC-1 this case "advanced" onto the same route and paid a third inference.
		selfJudgedDraft := nonTerminalFiller && !placeholderOnly && !l.config.JudgeIndependentlyRouted
		if !selfJudgedDraft {
			return l.terminateSameRouteNoProgress(ctx, session, route, resp, placeholderOnly, nonTerminalFiller, toolResultsSeen), nil
		}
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
	// content is not a candidate answer, and the one gate that matters runs where the answer is
	// actually chosen (answerMayStand, below and in finalizeContent).
	if len(resp.ToolCalls) > 0 {
		session.AddAssistantMessageWithReasoning(scrubControlSentinels(resp.Content), resp.ReasoningContent, resp.ToolCalls, "think")
		return ActionAct, nil
	}

	if continueNeeded, reason, details := reflectionMissingRequiredActionEvidence(session, resp.Content); continueNeeded {
		artifact := session.BuildContinuationArtifact(reason, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("think_continues_execution", "warning",
				"normal think still lacks required action proof",
				"The pipeline required action-specific proof for this turn, but the normal think response tried to finalize before that proof existed.",
				details,
			)
		}
		return ActionThink, nil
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
	// answer (better than the deterministic synthesizeFromToolResults skeleton) for the weak-model empty
	// case. This is a code-forced refinement of the design vote's "reflect-as-finalizer" (which would
	// re-infer EVERY no-tool turn, doubling inference and risking drift); see .swarm/bus/escalations.md.
	if strings.TrimSpace(resp.Content) == "" && toolResultsSeen > 0 {
		return ActionReflect, nil
	}

	// LAST POINT AT WHICH THE LOOP CAN STILL ACT. This draft is about to become the turn's answer,
	// so adjudicate it before committing it: is it a substantive answer to what was asked?
	//
	// A rejected draft returns ActionNoOp -- the loop's OWN existing bounded retry (noOpCount
	// against IdleThreshold), the same bound the removed placeholder retry rode. No new budget is
	// introduced, and the retry happens with tools still live, so the model can do the work rather
	// than merely re-word the non-answer. Nothing is persisted, so a rejected draft cannot be read
	// back as the turn's answer by a later terminal path.
	//
	// This also subsumes the empty-content retry that a placeholder list used to own: an empty
	// draft is not an answer, and it reaches here only when there was no tool evidence to send to
	// the reflect finalizer above.
	if !l.answerMayStand(ctx, session, resp.Content) {
		// A SELF-ADJUDICATING judge's rejection does not drive the retry either. The same rule
		// already governs destruction at the terminal path -- a verdict from the model that wrote
		// the draft is not independent, so it does not get to throw the answer away -- and
		// re-running that same model on its own say-so is that error spending TIME instead of
		// answers. It is re-work with no new information: the retry exists so a better-informed
		// pass can do the work, and nothing here is better informed.
		//
		// MEASURED (2026-08-13 release soak, baseline-primary, 76 turns): the judge upheld 152 of
		// 191 verdicts (80% rejected), 61 rejections forced a retry with tools live, 38 of 39 loop
		// terminations were same_route_no_progress, and the judge alone took 3853s of 14829s of
		// model time. Half the turns churned to termination instead of answering. Rescuing the
		// draft at the terminal path (rememberRejectedDraft) saved the ANSWER; the loop still paid
		// every retry to reach it, and that cost was the longest stage in the suite.
		//
		// The draft still stands as the turn's answer rather than being committed here, so the
		// rejection is not simply ignored: finalizeContent applies its existing policy, which keeps
		// readable tool evidence ahead of it and reports the honest limitation when nothing can
		// replace it.
		// ONE retry, not none. The retry is not pure waste: when the first draft really is
		// scaffolding, the second pass produces a real answer, and that recovery is pinned by
		// TestLoop_RetriesDraftTheJudgeRejectsAsAnswer and the turn-budget test. What the measured
		// data condemns is the SECOND and later retries, where the same model re-judges its own
		// re-worded output and the loop churns to same_route_no_progress. So a self-adjudicating
		// judge gets exactly one recovery pass, then stands down.
		if !l.config.JudgeIndependentlyRouted && l.selfAdjudicatedRetryUsed() {
			l.recordDraftRejectedAsAnswer(ctx, session, turn, resp.Content, dispositionSelfAdjudicatedRetryExhausted)
			l.rememberRejectedDraft(resp.Content)
			return ActionFinish, nil
		}
		l.recordDraftRejectedAsAnswer(ctx, session, turn, resp.Content, dispositionRetriedWithToolsLive)
		// An INDEPENDENT judge keeps its retry authority: the verdict is a real second opinion, so
		// the loop re-runs with tools live and tries to do better. Nothing is persisted, so a
		// rejected draft cannot be read back as the turn's answer by a later terminal path.
		l.rememberRejectedDraft(resp.Content)
		return ActionNoOp, nil
	}

	// Defensive scrub: the line-aware detectContinueExecution lives in the reflect phase, not here.
	// If the model nevertheless emits the sentinel during a normal think turn (e.g. a regression in
	// prompt shaping), scrubControlSentinels strips it before persistence so the literal control
	// token never reaches user-visible chat (R-AGENT-198).
	session.AddAssistantMessageWithPhase(scrubControlSentinels(resp.Content), nil, "think")
	return ActionFinish, nil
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
	var req *llm.Request
	if continuation != nil {
		overlay := []string{continuationInstruction, continuation.RenderOverlay()}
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
		constrainBrowserRefsToLiveSet(req.Tools, l.browser.CurrentRefs())
	}
	// F-A5: carry any routes this turn has excluded after a no-progress churn so the
	// selector advances to a fallback instead of re-churning the dead route.
	l.mu.Lock()
	for r := range l.avoidedRoutes {
		req.AvoidRoutes = append(req.AvoidRoutes, r)
	}
	l.mu.Unlock()
	if phaseInstruction, constrained := constrainRequestToolsForArtifactWritePhase(session, req); constrained {
		req.Messages = append(req.Messages, llm.Message{
			Role:    "system",
			Content: phaseInstruction,
		})
	}
	if phaseInstruction, constrained := constrainRequestToolsForMemoryActionPhase(session, req, l.tools); constrained {
		req.Messages = append(req.Messages, llm.Message{
			Role:    "system",
			Content: phaseInstruction,
		})
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("memory_action_phase_shaped", "info",
				"pinned recall_memory and steered the turn to read memory before answering",
				"The turn required memory-read evidence but had not yet called recall_memory, so the framework pinned that tool into the request and instructed the model to read memory rather than describe its contents from assumption.",
				map[string]any{"source": "memory_action_phase"},
			)
		}
	}
	if phaseInstruction, constrained := constrainRequestToolsForDelegationPhase(session, req, l.tools); constrained {
		req.Messages = append(req.Messages, llm.Message{
			Role:    "system",
			Content: phaseInstruction,
		})
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("delegation_phase_shaped", "info",
				"pinned orchestrate-subagents and steered the turn to delegate",
				"The turn required delegation evidence but had not yet invoked orchestrate-subagents, so the framework pinned that tool into the request and instructed the model to invoke it rather than narrate or do the work itself.",
				map[string]any{"source": "delegation_phase"},
			)
		}
	}
	return req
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
func (l *Loop) handleLengthTruncation(ctx context.Context, session *Session, route string, resp *llm.Response) (bool, Action) {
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
	// One bounded continuation forcing a direct, concise answer with fresh budget.
	artifact := session.BuildContinuationArtifact(lengthTruncationContinuation, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	return true, ActionThink
}
