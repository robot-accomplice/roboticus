// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"os"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"strings"

	"github.com/rs/zerolog/log"
)

// promptFullTextEnvVar gates the OPTIONAL full-text capture of the assembled
// system prompt in the per-turn diagnostic trail. Off by default: the section
// inventory + length + hash settle duplication/bloat/drift questions from
// recorded state without persisting the full prompt every turn (diagnostic-store
// bloat) or its per-turn [BOUNDARY:<hex>] nonces. When set to "1", the
// boundary-STRIPPED full text is attached so a deeper RCA can read the exact
// assembled prompt; the strip guarantees no nonce reaches diagnostics.
const promptFullTextEnvVar = "ROBOTICUS_DIAG_PROMPT_FULLTEXT"

// recordPromptInventory captures the assembled, model-facing system prompt as a
// bounded RCA artifact (ordered section inventory with per-section occurrence
// counts + char lengths, total length, SHA-256 content hash) into the per-turn
// diagnostic trail, exactly once per turn. Rule 14: this is what lets a
// prompt-assembly claim — "## Tool Use is duplicated", section drift, bloat — be
// settled from RECORDED STATE instead of source-archaeology. The system prompt
// is stable across a turn's ReAct iterations, so the one-shot guard avoids
// re-recording an identical inventory on every think pass.
func (l *Loop) recordPromptInventory(ctx context.Context, req *llm.Request) {
	if req == nil {
		return
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}

	// The resolved window and the budget derived from it, recorded ONCE per turn.
	//
	// Nothing recorded these, and their absence cost two wrong diagnoses in one session: the only
	// trace of the budget was the "context budget exhausted" warning, which fires ONLY when the
	// budget is blown. So a correct budget looked identical to no budget at all, and the window had
	// to be back-solved from the warning's other fields. A number the system routinely gets wrong
	// must be observable when it is RIGHT, not merely when it fails.
	if obs != nil {
		obs.RecordEvent("context_budget_resolved", "info",
			"context window resolved and input budget derived",
			"Recorded the model context window this turn was budgeted against and the resulting input budget, so an over- or under-sized budget is visible in recorded state instead of being inferred from an overflow warning.",
			map[string]any{
				"model_context_window": l.modelContextWindow(),
				"input_budget":         l.context.InputBudget(),
			})
	}

	// Stable prefix: byte-stable within a session, so record its inventory once.
	if systemPrompt, ok := assembledSystemPrompt(req.Messages); ok {
		l.mu.Lock()
		already := l.promptInventoryRecorded
		l.promptInventoryRecorded = true
		l.mu.Unlock()
		if !already {
			l.emitPromptBand(obs, "system_prompt_assembled",
				"captured the assembled system-prompt section inventory + content hash",
				"Recorded the model-facing STABLE system-prompt prefix's section list, total size, and a content fingerprint so prompt duplication, bloat, or drift can be diagnosed from recorded state.",
				systemPrompt)
		}
	}

	// Dynamic grounding tail (## Active Skill Guidance, proof obligations, capability snapshot, runtime
	// metadata) is injected as its OWN system message AFTER the tool catalog and VARIES per turn. A
	// one-shot guard would capture only the first turn's tail and miss the very section an RCA needs to
	// confirm from recorded state whether the matched skill body actually reached the model on a given
	// turn. So re-record it whenever its content hash changes.
	if tail, ok := assembledDynamicTail(req.Messages); ok {
		inv := BuildPromptInventory(tail)
		l.mu.Lock()
		changed := inv.SHA256 != l.dynamicTailHash
		l.dynamicTailHash = inv.SHA256
		l.mu.Unlock()
		if changed {
			l.emitPromptBand(obs, "dynamic_grounding_assembled",
				"captured the assembled dynamic grounding-tail inventory + content hash",
				"Recorded the per-turn DYNAMIC system tail (skill guidance, proof obligations, capability snapshot, runtime metadata) section list, total size, and a content fingerprint so an RCA can confirm from recorded state whether the matched skill body reached the model this turn.",
				tail)
		}
	}
}

// emitPromptBand records one model-facing prompt band (the stable prefix or the dynamic grounding tail)
// as a diagnostics event: its section inventory, total size, and content hash, plus the sanitized full
// text when the ROBOTICUS_DIAG_PROMPT_FULLTEXT gate is set. Dedup is the CALLER's concern (the stable
// prefix records once; the dynamic tail records whenever its hash changes), so this helper only builds
// and emits.
func (l *Loop) emitPromptBand(obs llm.InferenceObserver, event, summary, detail, text string) {
	details := PromptInventoryDetails(BuildPromptInventory(text))
	if os.Getenv(promptFullTextEnvVar) == "1" {
		// Boundary-stripped so the captured text never carries the per-turn
		// [BOUNDARY:<hex>] nonces into the diagnostics store.
		details["full_text"] = StripBoundaryMarkers(text)
	}
	obs.RecordEvent(event, "ok", summary, detail, details)
}

// assembledSystemPrompt returns the model-facing system prompt from the request
// messages. The prompt is identified by ContextKind == llm.ContextKindSystem,
// not bare role "system" — memory, memory-index, ambient notes, and tool
// catalogs also ride as role "system" messages, so role alone would capture the
// wrong (or concatenated) text. The base system prompt is injected first
// (context.go injectPreamble), so the first ContextKindSystem message is it.
func assembledSystemPrompt(messages []llm.Message) (string, bool) {
	for _, m := range messages {
		if m.ContextKind == llm.ContextKindSystem {
			return m.Content, true
		}
	}
	return "", false
}

// assembledDynamicTail returns the model-facing DYNAMIC grounding tail: the separate system message
// (ContextKind == llm.ContextKindDynamicGrounding) the daemon injects AFTER the tool catalog so the
// stable prefix stays byte-stable for the KV cache. It carries the per-turn "## Active Skill Guidance"
// (matched instruction-skill body), proof obligations, capability snapshot, and runtime metadata, none
// of which the stable-prefix capture sees.
func assembledDynamicTail(messages []llm.Message) (string, bool) {
	for _, m := range messages {
		if m.ContextKind == llm.ContextKindDynamicGrounding {
			return m.Content, true
		}
	}
	return "", false
}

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
	toolResultsSeen := toolResultCount(session)
	if l.detectSameRouteNoProgress(ctx, route, resp, nonTerminalFiller, toolResultsSeen) {
		// F-A5: before giving up, try to ADVANCE off this dead route to a fallback.
		// Only terminate once the route can no longer be avoided (already excluded and
		// still churning, or no fallback exists) — surfacing a degraded turn on the
		// churning route while a healthy fallback sat unused was the recorded defect.
		if l.advanceOffChurningRoute(ctx, route) {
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
	if stands, rejection := l.answerVerdict(ctx, session, resp.Content); !stands {
		l.recordDraftRejectedAsAnswer(ctx, session, turn, resp.Content, "retried_with_tools_live")
		// Discarded from the CONVERSATION, but a QUALITY rejection is kept in hand for the turn: if
		// every draft is rejected and the loop terminates with nothing committed and no tool
		// evidence, this is the only candidate answer that ever existed, and finalizeContent decides
		// its fate. Scaffolding (a KIND rejection) is not retained, so a placeholder can never
		// surface this way. Nothing is persisted either way.
		l.rememberRejectedDraft(resp.Content, rejection)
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

// advanceOffChurningRoute excludes a no-progress route for the rest of the turn so the
// next inference routes to a fallback (F-A5). Returns false when the route is already
// excluded and still churning — the caller then terminates rather than loop forever. The
// per-route no-progress streak is reset so the fallback route gets a fresh budget; the
// avoided set is bounded by the number of distinct routes, and MaxLoopDuration/MaxTurns
// still cap the turn. A nil selector that ignores AvoidRoutes degrades safely: the same
// route churns again, the route is already avoided, and the turn terminates as before.
func (l *Loop) advanceOffChurningRoute(ctx context.Context, route string) bool {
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
