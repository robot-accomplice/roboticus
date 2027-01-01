// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
)

// act executes pending tool calls from the last LLM response.
func (l *Loop) act(ctx context.Context, session *Session) (Action, error) {
	pending := session.PendingToolCalls()
	if len(pending) == 0 {
		return ActionNoOp, nil
	}

	// Deferred parallel-safe calls run on every exit path (early finish, suspension, end of loop).
	// Results of guard-blocked calls were recorded at once, so put them back in call order.
	batch := &parallelBatch{loop: l}
	defer func() {
		batch.flush(ctx, session)
		if batch.used {
			ids := make([]string, len(pending))
			for i, tc := range pending {
				ids[i] = tc.ID
			}
			session.OrderToolResults(ids)
		}
	}()

	// Identical calls in one batch are one request (the parallel batch merges them), so the repeat
	// detector sees each distinct call once per batch. Counting every copy ended turn cf9d12b2
	// (2026-12-08) on a single batch of three list_mail_folders {} calls, before the model answered.
	inBatch := make(map[string]bool, len(pending))
	browserClickExecuted := false
	for i, tc := range pending {
		key := tc.Function.Name + ":" + tc.Function.Arguments
		if !inBatch[key] {
			inBatch[key] = true
			if l.detectLoop(tc.Function.Name, tc.Function.Arguments) {
				l.terminate("loop detected: repeated tool calls")
				return ActionFinish, nil
			}
		}
		// KOP-82 batch-confabulation shaping: a browser_click can navigate, submit, or open a
		// modal and invalidate every subsequent DOM ref. Defer any follow-up OperationWebActuate
		// call in the same batch until browser_read_page observes the updated page.
		if browserClickExecuted && agenttools.OperationClassForName(tc.Function.Name) == agenttools.OperationWebActuate {
			output := "[Deferred: read page first]: a prior browser_click in this batch may have changed the page or DOM refs. Call browser_read_page to observe the updated page before performing the next browser action."
			l.addToolResultAndRecord(ctx, session, tc, tc.Function.Name, tc.Function.Arguments, output, ledgervocab.ToolCallStatusSuppressed, false, 0)
			continue
		}
		if trigger := l.readOnlyExplorationTrigger(session, tc); trigger.fired {
			return l.stopReadOnlyExploration(ctx, session, pending[i:], trigger), nil
		}
		if action, stop := l.dispatchPendingToolCall(ctx, session, tc, batch); stop {
			return action, nil
		}
		switch tc.Function.Name {
		case "browser_click":
			browserClickExecuted = true
		case readPageToolName:
			browserClickExecuted = false
		}
	}

	// Wait for any parallel tool calls in this batch before checking turn-level
	// stop conditions so their outcomes are reflected in consecutiveToolErrors.
	batch.flush(ctx, session)
	if toolName, count, exceeded := l.exceededConsecutiveToolErrors(); exceeded {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_error_streak_stopped", "warn",
				"stopped loop after consecutive tool errors",
				"A tool failed repeatedly in a row regardless of arguments, so the framework stopped the loop to produce a final reply.",
				map[string]any{
					"guard":     "consecutive_tool_errors",
					"tool_name": toolName,
					"counter":   count,
					"limit":     maxConsecutiveToolErrors,
				})
		}
		l.terminate(fmt.Sprintf("loop terminated: %s failed %d times in a row", toolName, count))
		return ActionFinish, nil
	}

	// A denial that judged the sender or the tool cannot pass on retry, so the model gets no tools
	// again (KOP-394). It still writes the reply: reflect calls it once without tools and names the
	// refusal (buildReflectRequest). Ending here put the framework's sentence in place of the answer
	// and dropped the turn's evidence (35B bars turn 4dbd668a, 2026-12-07).
	if l.policyStoppedThisTurn() {
		return ActionReflect, nil
	}
	return ActionObserve, nil
}

func (l *Loop) dispatchPendingToolCall(ctx context.Context, session *Session, tc llm.ToolCall, batch *parallelBatch) (Action, bool) {
	// Error dedup: suppress duplicate failed tool calls (Rust: should_suppress_duplicate).
	// request_tools is exempt — it is a legitimate repeatable observe step whose
	// repeated invocations with different names are valid and must not be suppressed.
	callKey := tc.Function.Name + ":" + tc.Function.Arguments
	failCount := l.failedToolCallCount(callKey) + priorFailedSourceCount(session, tc.Function.Name, tc.Function.Arguments)
	if failCount >= 2 && tc.Function.Name != "request_tools" {
		l.suppressDuplicateFailedToolCall(ctx, session, tc, failCount)
		return ActionNoOp, false
	}

	execToolName := l.resolveExecutableToolName(ctx, session, tc)
	l.recordEvictionRegretIfMatched(ctx, execToolName, tc.Function.Arguments)
	if l.blockToolBeforeLookup(ctx, session, tc, execToolName) {
		return ActionNoOp, false
	}
	tool := l.tools.Get(execToolName)
	if tool == nil {
		l.resetReadOnlyExploration()
		l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, "unknown tool", ledgervocab.ToolCallStatusUnknownTool, true, 0)
		return ActionNoOp, false
	}

	tctx := l.prepareToolContext(ctx, session, tc.ID)
	normFactory := l.normalizer
	if normFactory == nil {
		normFactory = agenttools.NewNormalizationFactory()
	}
	execArgs, ok := l.normalizeToolExecutionArgs(ctx, session, tc, execToolName, tctx, normFactory)
	if !ok {
		return ActionNoOp, false
	}
	replayFingerprint := agenttools.ReplayFingerprintForCall(execToolName, execArgs)
	if blocked, suspended := l.checkToolExecutionGates(ctx, session, tc, execToolName, execArgs, replayFingerprint); blocked {
		if suspended {
			return ActionObserve, true
		}
		return ActionNoOp, false
	}

	// Thread the real per-call consent signal to the tool: it is set only when an enabled
	// approval gate actually cleared this call, so a consent-gated tool (camera_capture) submits
	// granted consent only when a human granted it, never a hardcoded grant.
	tctx.ConsentConfirmed = l.consentConfirmedForCall(execToolName, execArgs)
	tctx.UntrustedSource = session.TurnOutsideAuthorSource()

	call := &parallelCall{tc: tc, toolName: execToolName, args: execArgs, tool: tool, tctx: tctx, callKey: callKey, fingerprint: replayFingerprint, norm: normFactory}
	if batch.canJoin(tool) {
		batch.add(ctx, session, call)
		return ActionNoOp, false
	}
	// A call that cannot join runs alone, after every earlier deferred call has finished and
	// recorded, so a stateful tool sees the calls before it in the order the model wrote them.
	batch.flush(ctx, session)
	runParallelCall(ctx, call)
	l.finishToolCall(ctx, session, call)
	return ActionObserve, l.suspended != nil
}

func (l *Loop) blockToolBeforeLookup(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string) bool {
	// Subagent scope runs BEFORE the surface guard: blockToolNotOnSurface auto-hydrates catalog
	// tools and admits operator-approved resumed calls, either of which would otherwise
	// re-admit a tool the subagent's allow-list excludes.
	return l.blockToolNotAllowedForSubagent(ctx, session, tc, execToolName) ||
		l.blockToolNotOnSurface(ctx, session, tc, execToolName) ||
		l.blockMutatingToolUnderReadOnly(ctx, session, tc, execToolName) ||
		l.blockArtifactWriteBeforeSourceRead(ctx, session, tc, execToolName) ||
		l.blockRedundantSourceReadForArtifactWrite(ctx, session, tc, execToolName)
}

func (l *Loop) prepareToolContext(ctx context.Context, session *Session, toolCallID string) *ToolContext {
	tctx := l.buildToolContext(session)
	tctx.ToolCallID = toolCallID
	baseRequestTools := buildRequestToolsHook(ctx, session, l.tools, l.embedder)
	tctx.RequestTools = func(names []string) ([]string, []string) {
		loaded, unknown := baseRequestTools(names)
		l.markHydratedTools(loaded)
		return loaded, unknown
	}
	tctx.ListTools = buildListToolsHook(ctx, l.tools, l.embedder)
	tctx.SearchCapabilities = buildSearchCapabilitiesHook(session, l.tools, l.embedder)
	tctx.FetchAsset = l.fetchAsset
	return tctx
}

func (l *Loop) checkToolExecutionGates(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string, replayFingerprint agenttools.ReplayFingerprint) (blocked, suspended bool) {
	if l.blockMutationContract(ctx, session, tc, execToolName, execArgs) ||
		l.suppressDuplicateReplay(ctx, session, tc, execToolName, execArgs, replayFingerprint) ||
		l.enforceToolPolicy(ctx, session, tc, execToolName, execArgs) {
		return true, false
	}
	// The turn-taint gate runs before the approval gate (KOP-311), so a send whose argument
	// came from untrusted text asks the operator and never takes operator-chat auto-approval.
	if l.honorResumedDecision(ctx, session, tc, execToolName, execArgs) ||
		l.enforceTurnTaint(ctx, session, tc, execToolName, execArgs) ||
		l.enforceApprovalGate(ctx, session, tc, execToolName, execArgs) {
		return true, l.suspended != nil
	}
	return l.blockRecoveredExfilComposition(ctx, session, tc, execToolName, execArgs), false
}

// persist saves state after an observation cycle.
func (l *Loop) persist(ctx context.Context, session *Session) {
	if l.memory != nil && !l.config.DisableMemoryIngest && !core.MemoryIngestDisabledFromCtx(ctx) {
		l.memory.IngestTurn(ctx, session)
	}
}

// transition moves the state machine based on the action taken.
func (l *Loop) transition(action Action) {
	l.mu.Lock()
	defer l.mu.Unlock()

	switch action {
	case ActionThink:
		l.noOpCount = 0
		l.state = StateThinking
	case ActionAct:
		l.noOpCount = 0
		l.state = StateActing
	case ActionObserve:
		l.noOpCount = 0
		l.state = StateObserving
	case ActionPersist:
		l.state = StatePersisting
	case ActionReflect:
		l.noOpCount = 0
		l.state = StateReflecting
	case ActionNoOp:
		l.noOpCount++
		if l.noOpCount >= l.config.IdleThreshold {
			l.state = StateIdle
		} else {
			l.state = StateThinking
		}
	case ActionFinish:
		l.state = StateDone
	}
}

// terminate forces the loop to Done with a reason.
func (l *Loop) terminate(reason string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state = StateDone
	l.doneReason = reason
}

// truncate limits a string to maxLen characters.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return textutil.TruncateBytes(s, maxLen) + "..."
}

func successfulReplayCount(session *Session, toolName string, fingerprint agenttools.ReplayFingerprint) int {
	if session == nil || fingerprint.Key == "" {
		return 0
	}
	count := 0
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || msg.Name != toolName {
			continue
		}
		// The executor's typed verdict, not the "Error: " text prefix: compaction rewrites tool
		// content, and a tool's own output can start with that word.
		if msg.ToolFailed {
			continue
		}
		if proofFingerprint := agenttools.ReplayFingerprintForResult(toolName, "", msg.Metadata); proofFingerprint.Key == fingerprint.Key {
			count++
		}
	}
	return count
}

// consentConfirmedForCall reports whether an interactive per-call human confirmation actually cleared
// this tool call. Only an ENABLED approval gate does that, and this is read only after
// enforceApprovalGate approved the call (a denied gate skips execution and never reaches here). With
// approvals disabled the framework warn-and-proceeds, so no human confirmed the specific call and this
// returns false. A consent-gated tool (camera_capture) reads it via ToolContext.ConsentConfirmed so it
// never claims a grant it did not receive, keeping camera.require_consent a live gate in every
// configuration rather than dead code the tool always satisfies.
//
// It asks ClassifyCall, not ClassifyTool, because an [[approvals.rules]] entry decides per call.
// The two disagree in both directions, and the allow direction is a consent bypass: an "allow" rule
// lifts a tool out of gated_tools, so the gate runs the call with no human in it while ClassifyTool
// still reports ToolGated. Reading the tool name alone would then tell camera_capture that a human
// confirmed a capture nobody saw. The same call the gate decided must be the call read here.
func (l *Loop) consentConfirmedForCall(execToolName, execArgs string) bool {
	if l.approvals == nil || !l.approvals.Enabled() {
		return false
	}
	classification, _ := l.approvals.ClassifyCall(execToolName, execArgs, l.registeredTool(execToolName))
	return classification == policy.ToolGated
}
