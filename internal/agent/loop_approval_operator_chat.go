package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kopos/internal/agent/policy"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
)

// operatorChatChannel is the one channel whose operator message counts as the approval.
const operatorChatChannel = "telegram"

// tryOperatorChatAutoApprove approves a gated call when the operator asked for it in their own
// Telegram message, the chat holds no other sender, and nothing outside entered the session
// before the call. The operator's
// instruction is the approval (Jon, 2026-11-18). Outside text read at any point in the session
// may carry an injected instruction that the model still follows, so that case keeps the normal
// gate.
//
// It returns true only when the call is approved and may run. The approval is recorded with
// Operator "operator_chat:<channel>:<sender>" so every auto-approval has an audit trail.
func (l *Loop) tryOperatorChatAutoApprove(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	claim := session.SecurityClaim
	if !isOperatorChatClaim(claim) || session.SharedChat() ||
		sessionReadOutsideContent(session.Messages()) {
		return false
	}
	approvalID := l.gateApprovalID(ctx, session, tc, execToolName, execArgs)
	if l.approvals.Status(approvalID) != "" {
		return false // a request is already open or decided; the gate owns it
	}
	operator := fmt.Sprintf("operator_chat:%s:%s", claim.Channel, claim.SenderID)
	fields := map[string]any{
		"approval_id": approvalID, "tool_call_id": tc.ID, "tool_name": execToolName,
		"sender_id": claim.SenderID, "channel": claim.Channel, "outside_content_read": false,
	}
	err := l.approvals.RecordOperatorApproval(approvalID, execToolName, execArgs, session.ID,
		core.TurnIDFromCtx(ctx), approvalRequester(session), operator)
	if errors.Is(err, policy.ErrApproverNotAllowed) {
		recordGateEvent(ctx, "tool_call_operator_chat_not_approver", "warning",
			"operator chat identity is not a listed approver",
			"The operator asked in chat, but approvals.approvers does not list this chat identity, so the normal approval request applies.",
			fields)
		return false
	}
	if err != nil {
		return false
	}
	recordGateEvent(ctx, "tool_call_auto_approved_operator_chat", "ok",
		"gated tool call approved by the operator's chat instruction",
		"The operator's own Telegram message asked for this turn and the session read no outside content before the call, so the instruction is the approval.",
		fields)
	return true
}

func isOperatorChatClaim(claim *core.SecurityClaim) bool {
	return claim != nil && claim.Authority == core.AuthorityOperator && claim.Channel == operatorChatChannel
}

// sessionReadOutsideContent reports whether any message in the session can carry text that the
// operator did not write. It scans the whole session, not only the current turn: an injected
// instruction read in an earlier turn stays in the model's context.
//
// It fails closed. A tool result counts as outside content unless the framework wrote it, a
// compaction summary counts because it can restate earlier outside text, and a user message
// counts when it carries media, because the operator did not write what the media says.
func sessionReadOutsideContent(messages []llm.Message) bool {
	for _, m := range messages {
		if isCompactionSummary(m) || mayCarryOutsideText(m) || userMessageCarriesOutsideText(m) {
			return true
		}
	}
	return false
}

// userMessageCarriesOutsideText reports whether a user message holds a part the operator did
// not type. Two cases reach the model inside a message with role "user". Media ingress turns
// an attachment into a content part and a voice note into its transcript. A forwarded message
// relays someone else's words as plain text, and the channel marks that text with
// llm.ProvenanceForwarded. Both are third-party text, whoever sent the message.
func userMessageCarriesOutsideText(m llm.Message) bool {
	if m.Role != "user" {
		return false
	}
	for _, p := range m.ContentParts {
		if p.Type != "" && p.Type != llm.ContentPartText {
			return true
		}
		if p.Provenance == llm.ProvenanceForwarded {
			return true
		}
	}
	return false
}

func isCompactionSummary(m llm.Message) bool {
	return m.Role == "system" && strings.HasPrefix(m.Content, contextSummaryPrefix)
}

// mayCarryOutsideText reports whether a tool result can hold third-party text. A framework
// refusal (blocked, denied, timed out) and an empty result hold none. Any other result holds
// outside text unless its tool returns only framework-written text.
func mayCarryOutsideText(m llm.Message) bool {
	if m.Role != "tool" || m.Content == "" {
		return false
	}
	switch m.ToolStatus {
	case "", db.ToolCallStatusSuccess, db.ToolCallStatusError:
		return !agenttools.ResultIsFrameworkAuthored(m.Name)
	default:
		return false
	}
}

func recordGateEvent(ctx context.Context, eventType, status, summary, detail string, fields map[string]any) {
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent(eventType, status, summary, detail, fields)
	}
}
