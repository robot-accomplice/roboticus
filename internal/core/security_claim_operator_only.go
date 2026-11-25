package core

// instructionExemptChannels are the system's own surfaces, where no outside sender speaks.
// Jon, 2026-11-17: "Only the operator may instruct the EA to do anything." On every other channel a
// message from a sender who is not the operator is data, not an instruction: it must not start a
// tool call, a direct stage, or a delegation. The channel allowlist still admits the sender, so the
// EA can read and answer the message; it cannot act on it.
//
// The set lists exemptions, not covered channels, so the rule fails closed: a new messaging adapter
// is under the rule before anyone remembers to list it. An empty channel is refused too: an inbound
// message with no platform resolves to one.
//   - "cron": the scheduler runs a job the operator set up. stageAuthority caps the run at the
//     authority of the job's creator, so a job cannot do more than its creator could.
//   - "api": the HTTP API. It binds to loopback and needs the API key, which only the operator holds.
//
// The control surface ("control") is not listed: it resolves to Operator and passes on authority.
var instructionExemptChannels = map[string]bool{ChannelCron: true, ChannelAPI: true}

// InstructionRefused reports that this turn must not start a tool call or an agent action.
//
// It reuses the effective authority level, so "operator" means exactly what it means elsewhere:
// security.operator_sender_ids (ClaimSourceOperatorIdentity) or an RBAC owner binding. A claim the
// injection-caution cap lowered below Operator is refused too: the rule fails closed. A nil claim
// is not a channel turn and is not refused here.
func (c *SecurityClaim) InstructionRefused() bool {
	return c != nil && !instructionExemptChannels[c.Channel] && c.Authority != AuthorityOperator
}
