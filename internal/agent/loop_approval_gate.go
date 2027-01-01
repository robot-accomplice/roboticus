// Code organization: part of package agent, split from loop_dispatch.go by responsibility (the approval gate) to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
)

// enforceApprovalGate applies the operator's approval policy to one tool call. It
// returns true when the call must NOT execute.
//
// The gate is FAIL CLOSED when approvals.enabled is true: a gated tool waits for an
// operator decision, and an unknown, denied, cancelled or expired decision never runs
// the tool. The wait NEVER blocks the turn: see yieldForApproval.
func (l *Loop) enforceApprovalGate(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.approvals == nil {
		return false
	}
	// Blocked tools are rejected outright. A gated tool waits for an operator decision
	// when approvals.enabled is true. It logs a warning and proceeds only when approval
	// enforcement is off, which the branch below states again at the point it happens.
	//
	// ClassifyCall, not ClassifyTool: an [[approvals.rules]] entry decides on the CALL's arguments,
	// so the same tool can pass for an internal recipient and ask for an external one. matchedRule
	// names the rule that decided, and rides into the diagnostics so an operator reading the event
	// trail can tell which of several rules acted.
	classification, matchedRule := l.approvals.ClassifyCall(execToolName, execArgs, l.registeredTool(execToolName))
	switch classification {
	case policy.ToolBlocked:
		l.resetReadOnlyExploration()
		output, reasonCode, detail := policy.DescribeBlockedCall(execToolName, matchedRule)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_blocked_by_approval", "error",
				"tool call blocked by approval policy",
				detail,
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"reason_code":  reasonCode,
					"matched_rule": matchedRule,
				},
			)
		}
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, ledgervocab.ToolCallStatusBlocked, true, 0)
		log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("tool call blocked by approval classification")
		return true
	case policy.ToolGated:
		if !l.approvals.Enabled() {
			// Approval enforcement is off: keep the audited warn-and-proceed behavior so a
			// gated_tools list without approvals.enabled never silently changes execution
			// semantics.
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_gated", "warning",
					"gated tool executed without explicit approval",
					"The framework executed a tool configured as gated. Approval enforcement is off (approvals.enabled=false), so gated tools proceed with a warning for the audit log.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"reason_code":  "tool_gated",
						"matched_rule": matchedRule,
					},
				)
			}
			log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("gated tool executed (approval enforcement off)")
			return false
		}
		// Enforce by YIELD-RESUME: the turn suspends at the gated call and a reconciler
		// resumes it after the operator decides. There is no synchronous model.
		//
		// WHY THE SYNCHRONOUS BLOCK IS GONE. It held the turn goroutine on
		// ApprovalManager.Wait until the operator answered or approvals.timeout_seconds
		// ran out, and the timeout is the whole turn budget. Measured on loyd
		// (2026-11-21, turn e94003fa6d8d1a75e1227ce4468a646a): the model produced a valid
		// write_file call in 95.3s, the gate then waited 804.6s for a person who never
		// answered, and the turn died at the 900s ceiling. 89% of that turn was the
		// framework waiting. The wait also buys nothing the yield does not: the operator
		// decides at their own pace either way, and only the yield survives a restart.
		if l.tryOperatorChatAutoApprove(ctx, session, tc, execToolName, execArgs) {
			return false
		}
		return l.yieldForApproval(ctx, session, tc, execToolName, execArgs)
	}
	return false
}

// yieldForApproval is the async (yield-resume) gate for a gated tool call. On each entry it
// reads the persisted decision: approved -> proceed to execution (idempotent, because a call
// with a committed tool-result message is no longer pending); denied/timed_out -> record a
// model-visible result and skip; pending/unknown -> open the request on first sight and
// SUSPEND the turn (set l.suspended), returning skip so act/Run unwind and Run returns
// ErrTurnSuspended. The turn goroutine is freed; a reconciler re-runs the turn after approval.
func (l *Loop) yieldForApproval(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	return l.yieldForFlaggedApproval(ctx, session, tc, execToolName, execArgs, policy.UntrustedArgument{})
}

// yieldForFlaggedApproval is yieldForApproval for a call the turn-taint gate held. The flag goes
// on the new request, so the notice quotes the untrusted span.
func (l *Loop) yieldForFlaggedApproval(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string, flag policy.UntrustedArgument) bool {
	approvalID := resolveAsyncApprovalID(ctx, tc, session.ID, execToolName, execArgs)
	switch l.approvals.Status(approvalID) {
	case policy.ApprovalApproved:
		if expected := l.approvals.PageBinding(approvalID); expected != "" {
			actual := ""
			if l.browser != nil {
				actual = sanitizedPageBinding(l.browser.CurrentURL())
			}
			if actual == "" || actual != expected {
				l.resetReadOnlyExploration()
				output := fmt.Sprintf(
					"Tool %s was approved for page %s, but the browser is now on %s. "+
						"Refusing to run the approved action on a different page. "+
						"Navigate back to the intended page, read it again, and request a fresh approval if you still need to act.",
					execToolName, expected, displayPageBinding(actual),
				)
				l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, ledgervocab.ToolCallStatusBlocked, true, 0)
				if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
					obs.RecordEvent("tool_call_approval_stale_page", "error",
						"approved browser action refused because active page changed",
						"The parked approval was bound to a different page than the browser's current page, so the framework refused to execute it.",
						map[string]any{
							"approval_id":   approvalID,
							"tool_name":     execToolName,
							"approved_page": expected,
							"current_page":  displayPageBinding(actual),
						},
					)
				}
				log.Warn().
					Str("approval_id", approvalID).
					Str("tool", execToolName).
					Str("approved_page", expected).
					Str("current_page", displayPageBinding(actual)).
					Msg("refused approved browser tool call after active page changed")
				return true
			}
		}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_approved", "ok",
				"gated tool call approved (resumed)",
				"The operator approved the gated tool call; the suspended turn resumed and will now run it.",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName})
		}
		return false // proceed to execution
	case policy.ApprovalDenied, policy.ApprovalTimedOut:
		l.resetReadOnlyExploration()
		output := fmt.Sprintf("Tool %s was not approved by the operator; it did not run. "+
			"Ask the operator to approve it, or choose a different action.", execToolName)
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, string(l.approvals.Status(approvalID)), true, 0)
		l.rememberApprovalRefusal(execToolName, l.approvals.Status(approvalID))
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_denied_by_approval", "error",
				"gated tool call not approved",
				"The gated tool call was denied or timed out awaiting approval, so it did not run.",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName})
		}
		return true // skip; the loop continues so the model sees the denial
	default: // pending (already open, re-entered) or unknown (first sight)
		if l.approvals.Status(approvalID) == policy.ApprovalStatus("") {
			l.approvals.RequestFlaggedApproval(approvalID, execToolName, execArgs, session.ID, core.TurnIDFromCtx(ctx), approvalRequester(session), flag)
			if isPageBoundBrowserTool(execToolName) && l.browser != nil {
				if binding := sanitizedPageBinding(l.browser.CurrentURL()); binding != "" {
					l.approvals.SetPageBinding(approvalID, binding)
				}
			}
		}
		l.suspended = &suspendInfo{approvalID: approvalID, toolName: execToolName, toolCallID: tc.ID}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_suspended_for_approval", "warning",
				"turn suspended awaiting operator approval",
				"A gated tool call yielded the turn. It resumes when the operator answers the question in their own chat, or approves it in the approvals API. Either decision goes through the same ApprovalManager and the same reconciler.",
				map[string]any{"approval_id": approvalID, "tool_call_id": tc.ID, "tool_name": execToolName})
		}
		return true // skip; act/Run unwind and Run returns ErrTurnSuspended
	}
}

// approvalRequester reads WHO asked for this turn from the claim the pipeline resolved onto the
// session (stage 8). It is recorded with the approval so the reconciler can rebuild THIS turn's
// authority on resume -- a resume continues the original turn, and without the requester it resolves
// to anonymous/External, gets the approved tool refused, and strands the row under at-most-once.
//
// A zero Requester means unknown (no claim resolved, e.g. a non-channel turn) and is recorded as
// empty. The reconciler must treat empty as unknown rather than build a claim for sender "".
func approvalRequester(session *Session) policy.Requester {
	if session == nil || session.SecurityClaim == nil {
		return policy.Requester{}
	}
	return policy.Requester{
		SenderID: session.SecurityClaim.SenderID,
		Platform: session.SecurityClaim.Channel,
		ChatID:   session.ReplyRecipient,
	}
}

// gateApprovalID is the ID the gate uses for this call, so an approval recorded before the
// gate runs is the one the gate reads.
func (l *Loop) gateApprovalID(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) string {
	return resolveAsyncApprovalID(ctx, tc, session.ID, execToolName, execArgs)
}

// registeredTool returns the registered tool for name, or nil when the loop has no registry or
// the name is not registered. ClassifyCall takes a nil tool and falls back to the name lists, so
// both approval call sites read the tool through this one nil-safe path.
func (l *Loop) registeredTool(name string) tools.Tool {
	if l.tools == nil {
		return nil
	}
	return l.tools.Get(name)
}

// isPageBoundBrowserTool reports whether a tool acts on the currently loaded browser document
// (element refs, form inputs, or page JS), so a parked approval must be bound to the page it was
// requested against (KOP-170).
func isPageBoundBrowserTool(name string) bool {
	switch name {
	case "browser_click", "browser_type", "browser_set_file_input", "browser_evaluate":
		return true
	default:
		return false
	}
}

// sanitizedPageBinding normalizes a URL to scheme://host/path for approval page binding,
// stripping credentials, query parameters, and fragments so tokens or session IDs never leak
// into approval records or event logs.
func sanitizedPageBinding(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Host)
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	return scheme + "://" + host + path
}

func displayPageBinding(binding string) string {
	if binding == "" {
		return "(no active page)"
	}
	return binding
}
