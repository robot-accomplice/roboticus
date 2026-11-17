package core

// operatorOnlyChannels are the inbound channels where only the operator may instruct the EA.
// Jon, 2026-11-17: "Only the operator may instruct the EA to do anything." On these channels a
// message from any other sender is data, not an instruction: it must not start a tool call, a
// direct stage, or a delegation. The channel allowlist still admits the sender, so the EA can
// read and answer the message; it cannot act on it.
//
// Slack only for now. The other inbound channels (email, Telegram, Discord, Signal, WhatsApp)
// still let an allowlisted Peer run RiskCaution tools. Adding them changes their behavior and
// needs Jon's decision, so they are not in this set.
var operatorOnlyChannels = map[string]bool{"slack": true}

// InstructionRefused reports that this turn must not start a tool call or an agent action.
//
// It reuses the effective authority level, so "operator" means exactly what it means elsewhere:
// security.operator_sender_ids (ClaimSourceOperatorIdentity) or an RBAC owner binding. A claim the
// injection-caution cap lowered below Operator is refused too: the rule fails closed. A nil claim
// is not a channel turn and is not refused here.
func (c *SecurityClaim) InstructionRefused() bool {
	return c != nil && operatorOnlyChannels[c.Channel] && c.Authority != AuthorityOperator
}
