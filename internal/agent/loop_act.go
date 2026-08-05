// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/db"
	"roboticus/internal/textutil"
)

// act executes pending tool calls from the last LLM response.
func (l *Loop) act(ctx context.Context, session *Session) (Action, error) {
	pending := session.PendingToolCalls()
	if len(pending) == 0 {
		return ActionNoOp, nil
	}

	for _, tc := range pending {
		// Check loop detection.
		if l.detectLoop(tc.Function.Name, tc.Function.Arguments) {
			l.terminate("loop detected: repeated tool calls")
			return ActionFinish, nil
		}
		if l.shouldTerminateReadOnlyExploration(session, tc.Function.Name) {
			l.terminateReadOnlyExploration(ctx, session, tc)
			return ActionFinish, nil
		}

		// Error dedup: suppress duplicate failed tool calls (Rust: should_suppress_duplicate).
		// request_tools is exempt — it is a legitimate repeatable observe step whose
		// repeated invocations with different names are valid and must not be suppressed.
		// Cross-turn failures are folded in via priorFailedSourceCount: the loop is
		// rebuilt per turn, so a web source that already failed permanently in earlier
		// turns is invisible to the in-turn failedCalls map without this seed.
		callKey := tc.Function.Name + ":" + tc.Function.Arguments
		failCount := l.failedToolCallCount(callKey) + priorFailedSourceCount(session, tc.Function.Name, tc.Function.Arguments)
		if failCount >= 2 && tc.Function.Name != "request_tools" {
			l.suppressDuplicateFailedToolCall(ctx, session, tc, failCount)
			continue
		}
		execToolName := l.resolveExecutableToolName(ctx, session, tc)
		if l.blockToolNotOnSurface(ctx, session, tc, execToolName) {
			continue
		}
		if l.blockMutatingToolUnderReadOnly(ctx, session, tc, execToolName) {
			continue
		}
		if l.blockArtifactWriteBeforeSourceRead(ctx, session, tc, execToolName) {
			continue
		}
		if l.blockRedundantSourceReadForArtifactWrite(ctx, session, tc, execToolName) {
			continue
		}
		// Execute the tool.
		tool := l.tools.Get(execToolName)
		if tool == nil {
			l.resetReadOnlyExploration()
			l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, "unknown tool", db.ToolCallStatusUnknownTool, true, 0)
			continue
		}

		tctx := l.buildToolContext(session)
		tctx.RequestTools = buildRequestToolsHook(ctx, session, l.tools, nil)
		tctx.ListTools = buildListToolsHook(l.tools)
		tctx.FetchAsset = l.fetchAsset

		normFactory := l.normalizer
		if normFactory == nil {
			normFactory = agenttools.NewNormalizationFactory()
		}
		execArgs, ok := l.normalizeToolExecutionArgs(ctx, session, tc, execToolName, tctx, normFactory)
		if !ok {
			continue
		}
		if l.blockMutationContract(ctx, session, tc, execToolName, execArgs) {
			continue
		}
		replayFingerprint := agenttools.ReplayFingerprintForCall(execToolName, execArgs)
		if l.suppressDuplicateReplay(ctx, session, tc, execToolName, execArgs, replayFingerprint) {
			continue
		}

		if l.enforceApprovalGate(ctx, session, tc, execToolName, execArgs) {
			if l.suspended != nil {
				// Async approval yielded the turn: stop dispatching further calls; Run's
				// top-of-loop check terminates with ErrTurnSuspended.
				return ActionObserve, nil
			}
			continue
		}
		if l.enforceToolPolicy(ctx, session, tc, execToolName, execArgs) {
			continue
		}
		if l.blockRecoveredExfilComposition(ctx, session, tc, execToolName, execArgs) {
			continue
		}

		// Thread the real per-call consent signal to the tool: it is set only when an enabled
		// approval gate actually cleared this call, so a consent-gated tool (camera_capture) submits
		// granted consent only when a human granted it, never a hardcoded grant.
		tctx.ConsentConfirmed = l.consentConfirmedForCall(execToolName)

		toolStart := time.Now()
		result, err := tool.Execute(ctx, execArgs, tctx)
		toolDuration := time.Since(toolStart).Milliseconds()

		if err != nil {
			l.resetReadOnlyExploration()
			// Record failure for error dedup.
			l.recordFailedToolTrace(callKey, execToolName, toolDuration, err)
			output := fmt.Sprintf("error: %v", err)
			// Preserve the tool's own Output alongside the error. Dropping it is half of why the
			// (Result, error) contract was unusable for actuation: a tool that returned rich
			// recovery context AND an error lost the context, so tools that needed the context (the
			// browser handing back a freshly re-read page) had to return nil error instead -- and
			// were then recorded as "success" while failing.
			if result != nil && strings.TrimSpace(result.Output) != "" {
				// The tool's own Output on the error path (e.g. browser_read_page handing back a freshly
				// re-read page alongside a stale-ref error) is untrusted web content and must get the SAME
				// L4 injection defense as the success path -- otherwise a hostile page recorded here is the
				// exact cross-turn residual the success-path scan closes, on a path that skipped it.
				defended := l.scanAndDefendToolOutput(ctx, session, execToolName, result.Output)
				output = defended + "\n" + output
			}
			// Classify before recording. A confinement refusal is the FRAMEWORK declining, not
			// the tool breaking, and collapsing both into "error" is what left a refused
			// write_file indistinguishable from a genuine tool failure -- so a benchmark scored
			// the refusal as the model's quality. agenttools.ErrSandboxDenied carries the
			// distinction as a typed fact; recovering it from the message text is the
			// anti-pattern this replaces.
			status := db.ToolCallStatusError
			if errors.Is(err, agenttools.ErrSandboxDenied) {
				status = db.ToolCallStatusDeniedSandbox
			}
			l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, status, true, toolDuration)
			continue
		}

		result = l.normalizeAndScanToolResult(ctx, session, tc, execToolName, result, normFactory)
		l.recordToolSuccess(ctx, session, tc, execToolName, execArgs, result, replayFingerprint, toolDuration)
	}

	return ActionObserve, nil
}

// persist saves state after an observation cycle.
func (l *Loop) persist(ctx context.Context, session *Session) {
	if l.memory != nil {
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
		if strings.HasPrefix(msg.Content, "Error:") {
			continue
		}
		if proofFingerprint := agenttools.ReplayFingerprintForResult(toolName, "", msg.Metadata); proofFingerprint.Key == fingerprint.Key {
			count++
		}
	}
	return count
}

func isPlaceholderAssistantContent(content string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(content))
	switch trimmed {
	case "[assistant message]", "assistant message", "[assistant]", "assistant",
		"[agent message]", "agent message", "[agent]", "agent":
		return true
	default:
		return false
	}
}

func isPromissoryAssistantContent(content string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(content))
	switch {
	case trimmed == "":
		return false
	case strings.HasPrefix(trimmed, "let me check"),
		strings.HasPrefix(trimmed, "let me inspect"),
		strings.HasPrefix(trimmed, "let me look"),
		strings.HasPrefix(trimmed, "let me take a look"),
		strings.HasPrefix(trimmed, "next, i will"),
		strings.HasPrefix(trimmed, "next i will"),
		strings.HasPrefix(trimmed, "i will now"),
		strings.HasPrefix(trimmed, "i'll now"),
		strings.HasPrefix(trimmed, "i will proceed"),
		strings.HasPrefix(trimmed, "i'll proceed"),
		strings.HasPrefix(trimmed, "i will continue"),
		strings.HasPrefix(trimmed, "i'll continue"),
		strings.HasPrefix(trimmed, "i'll check"),
		strings.HasPrefix(trimmed, "i will check"),
		strings.HasPrefix(trimmed, "i'll inspect"),
		strings.HasPrefix(trimmed, "i will inspect"),
		strings.HasPrefix(trimmed, "i'll look"),
		strings.HasPrefix(trimmed, "i will look"),
		strings.HasPrefix(trimmed, "i'll take a look"),
		strings.HasPrefix(trimmed, "i will take a look"),
		strings.Contains(trimmed, "\nnext, i will"),
		strings.Contains(trimmed, "\nnext i will"),
		strings.Contains(trimmed, "\ni will continue"),
		strings.Contains(trimmed, "\ni'll continue"),
		strings.Contains(trimmed, "\ni will proceed"),
		strings.Contains(trimmed, "\ni'll proceed"),
		strings.Contains(trimmed, " i will proceed"),
		strings.Contains(trimmed, " i'll proceed"),
		strings.Contains(trimmed, " i will now proceed"),
		strings.Contains(trimmed, " i'll now proceed"),
		strings.Contains(trimmed, " i will now use"),
		strings.Contains(trimmed, " i'll now use"),
		strings.Contains(trimmed, " i will now continue"),
		strings.Contains(trimmed, " i'll now continue"),
		strings.Contains(trimmed, "continuing execution"),
		strings.Contains(trimmed, "executing the next step"):
		return true
	default:
		return false
	}
}

// consentConfirmedForCall reports whether an interactive per-call human confirmation actually cleared
// this tool call. Only an ENABLED approval gate does that, and this is read only after
// enforceApprovalGate approved the call (a denied gate skips execution and never reaches here). With
// approvals disabled the framework warn-and-proceeds, so no human confirmed the specific call and this
// returns false. A consent-gated tool (camera_capture) reads it via ToolContext.ConsentConfirmed so it
// never claims a grant it did not receive, keeping camera.require_consent a live gate in every
// configuration rather than dead code the tool always satisfies.
func (l *Loop) consentConfirmedForCall(execToolName string) bool {
	if l.approvals == nil || !l.approvals.Enabled() {
		return false
	}
	return l.approvals.ClassifyTool(execToolName) == policy.ToolGated
}
