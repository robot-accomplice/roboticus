package agent

import (
	"context"
	"errors"
	"fmt"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// WHY THERE IS NO CHANNEL LIST HERE ANY MORE. This held operatorChatChannel = "telegram", so an
// operator asking on Slack, Discord or any other connector got the normal gate while the same
// person asking on Telegram did not. Authority is a property of the IDENTITY, resolved by
// ResolveSecurityClaim from the operator ids and the RBAC principal, never of the transport. The
// claim already carries that decision, so a second, narrower rule here was a duplicate
// authority test that could only disagree with the first one.

// tryOperatorChatAutoApprove approves a gated call when the operator asked for it in their own
// message on a messaging connector and the chat holds no other sender. The operator's
// instruction IS the approval (Jon, 2026-11-18, restated 2026-11-23).
//
// WHY THERE IS NO OUTSIDE-CONTENT TEST ANY MORE. This also refused to auto-approve when any
// message in the session could hold text the operator did not write, on the ground that an
// injected instruction could ride the operator's authority. The rule disqualified every real
// session: an assistant that reads mail, lists Slack users or reads a diary holds third-party
// text within a few turns, and it then asked the operator to approve the very thing they had
// just typed. Jon ruled the question out (2026-11-23): "If an identified Operator or principal
// tells the agent to do something, no additional approval is required. Not only is the approval
// redundant and annoying it has zero security value because the agent is asking on the same
// channel on which it received the original request."
//
// THE REASONING IS THE CHANNEL. The question went back to the same chat that carried the
// instruction. Anyone who can write that chat can answer the question, so the question proves
// nothing that the instruction did not already prove. It bought no security and cost every
// useful turn.
//
// WHAT STILL GUARDS THIS PATH. The claim must resolve to operator authority on a chat connector
// (isOperatorChatClaim), the chat must hold no other sender (SharedChat), and the approver must
// be allowed by policy. A requester who is not an operator takes the normal gate unchanged.
//
// It returns true only when the call is approved and may run. The approval is recorded with
// Operator "operator_chat:<channel>:<sender>" so every auto-approval has an audit trail.
func (l *Loop) tryOperatorChatAutoApprove(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	claim := session.SecurityClaim
	// Rule 13: every exit records WHY. These were one composite condition that returned false
	// silently, so a turn that should have auto-approved and did not left nothing in the
	// diagnostic trail to say which of the three tests failed. That is exactly what the
	// 2026-11-23 slack_post_message investigation had to reconstruct from tool_call rows.
	guardFields := map[string]any{
		"tool_call_id": tc.ID, "tool_name": execToolName,
	}
	if claim != nil {
		guardFields["sender_id"] = claim.SenderID
		guardFields["channel"] = claim.Channel
	}
	switch {
	case !isOperatorChatClaim(claim):
		recordGateEvent(ctx, "tool_call_operator_chat_not_operator", "ok",
			"the requester is not an operator, so the normal approval applies",
			"Auto-approval needs an operator identity. This turn's security claim did not resolve to operator authority.",
			guardFields)
		return false
	case !core.ChannelCanDecideApproval(claim.Channel):
		// KOP-310: email never approves, and that includes the operator's own emailed instruction.
		// The question goes to a channel that can decide.
		recordGateEvent(ctx, "tool_call_operator_chat_channel_cannot_decide", "ok",
			"this channel cannot decide an approval, so the normal approval applies",
			"An instruction that arrived by email is not an approval. The question is asked on a channel that can decide.",
			guardFields)
		return false
	case session.SharedChat():
		recordGateEvent(ctx, "tool_call_operator_chat_shared_chat", "ok",
			"the chat holds other senders, so the normal approval applies",
			"Another person can write in this chat, so an instruction in it is not proof the operator asked.",
			guardFields)
		return false
	case instructionNotWrittenByOperator(session.Messages()):
		recordGateEvent(ctx, "tool_call_operator_chat_relayed_instruction", "ok",
			"the operator relayed this text rather than wrote it, so the normal approval applies",
			"The latest message from the operator is forwarded text. The words are somebody else's, so the operator relayed an instruction rather than gave one.",
			guardFields)
		return false
	}
	approvalID := l.gateApprovalID(ctx, session, tc, execToolName, execArgs)
	if status := l.approvals.Status(approvalID); status != "" {
		guardFields["approval_status"] = string(status)
		recordGateEvent(ctx, "tool_call_operator_chat_already_open", "ok",
			"a request for this call already exists",
			"The gate owns this approval id already, so auto-approval does not touch it.",
			guardFields)
		return false
	}
	operator := fmt.Sprintf("operator_chat:%s:%s", claim.Channel, claim.SenderID)
	fields := map[string]any{
		"approval_id": approvalID, "tool_call_id": tc.ID, "tool_name": execToolName,
		"sender_id": claim.SenderID, "channel": claim.Channel,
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
		"The operator asked for this turn in their own chat, and no other sender writes in that chat, so the instruction is the approval. A confirmation would go back to the same chat that carried the instruction, so it would prove nothing more.",
		fields)
	return true
}

// isOperatorChatClaim reports whether this turn was asked for by an operator in a chat.
//
// THE CHANNEL MUST BE A LISTED CHAT CONNECTOR, not any named channel. The rule here is "the
// operator's own message is the approval", and that holds only where a person wrote the message in
// a conversation. The control surface resolves to Operator authority with SenderID "operator" and
// no person in a chat at all, and the HTTP API resolves to whatever security.api_authority says,
// which an operator may set to Operator. Both would otherwise pass this test and skip the gate on
// every call they make. core.ChannelIsConnector answers that question in one place, from an
// allowlist of chat connectors; this file holds no channel list of its own (see the note at the
// top).
func isOperatorChatClaim(claim *core.SecurityClaim) bool {
	return claim != nil && claim.Authority == core.AuthorityOperator &&
		core.ChannelIsConnector(claim.Channel)
}

// instructionNotWrittenByOperator reports whether the message the agent is acting on holds text
// the operator relayed instead of wrote. It reads the LATEST message with role "user", which is
// the instruction, and nothing else in the session.
//
// WHY ONLY THE LATEST ONE. The rule is "the operator's own message is the approval". Only the
// message that carries the instruction can satisfy or fail that rule. A forward three turns ago
// is not the instruction, and scanning for it would disqualify every later typed request, which
// is the failure Jon reported on 2026-11-23.
//
// WHY IT STILL EXISTS AT ALL. A forwarded message relays someone else's words as plain text, and
// the channel marks that text with llm.ProvenanceForwarded. The operator transmitted the words;
// they did not choose them. "An identified Operator tells the agent to do something" is not
// satisfied by a stranger's instruction the operator passed on, so a forward keeps the gate. The
// question is not the redundant one Jon ruled out either: it does not travel back on the channel
// that carried the operator's instruction, because the operator gave none.
//
// MEDIA IS NOT CHECKED. An attachment or a voice note from the operator IS the operator telling
// the agent to do something, so refusing it contradicted the rule (Jon, 2026-11-23).
//
// No latest user message means no instruction to trust, so it fails closed.
func instructionNotWrittenByOperator(messages []llm.Message) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		for _, p := range messages[i].ContentParts {
			if p.Provenance == llm.ProvenanceForwarded {
				return true
			}
		}
		return false
	}
	return true
}

func recordGateEvent(ctx context.Context, eventType, status, summary, detail string, fields map[string]any) {
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent(eventType, status, summary, detail, fields)
	}
}
