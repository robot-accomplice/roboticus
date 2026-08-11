// Code organization: part of package agent. The assembled request's CONTENT contract.
package agent

import (
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// Everything upstream of this file polices the SIZE of the context: a token budget, a conversation
// floor, a tool-preamble cap, an evidence bound. None of it asks what the request is CARRYING. A
// request can sit comfortably inside its budget and still be unusable — missing the user's message,
// missing the tools it is told to call with, or holding a tool result whose call was trimmed away.
// Those are content faults, and every one of them has shipped: the v1.0.6 turn that lost the user's
// prompt and answered "the user has not provided instructions", and the current-turn evidence
// exemption that was added to prevent a repeat and instead removed the budget's only teeth.
//
// The size rules and the content rules fail differently. An oversized request is rejected loudly by
// the provider. A request missing a required class is ACCEPTED, answered, and wrong — so it needs
// its own check, stated as a contract rather than left implied across four selection functions.
//
// This check is diagnostic and self-repairing only where a fault is provider-fatal. It does not
// veto a turn: refusing to send is a worse outcome than sending a degraded request and saying so.

// contextContractRule identifies one content requirement, stable enough to grep for in recorded
// state and to ratchet on.
type contextContractRule string

const (
	// ruleCurrentUserPresent: the turn's own request must be in the request. Without it the model
	// answers a question it cannot see.
	ruleCurrentUserPresent contextContractRule = "current_user_present"
	// ruleSystemPresent: the agent's identity and rules must be present, or the turn is served by
	// a model with no instructions.
	ruleSystemPresent contextContractRule = "system_present"
	// ruleToolCallsPaired: every assistant tool_call needs its tool result and vice versa. An
	// orphan on either side is rejected outright by OpenAI-shaped providers, so this is the one
	// rule that repairs rather than only reports.
	ruleToolCallsPaired contextContractRule = "tool_calls_paired"
	// ruleToolsDeclaredWhenUsed: a request whose history shows tool calls must still carry tool
	// definitions. Otherwise the model reads a transcript of capabilities it no longer appears to
	// have, and reports itself unable to continue.
	ruleToolsDeclaredWhenUsed contextContractRule = "tools_declared_when_used"
)

// contextContractViolation is one unmet requirement, with enough detail to act on.
type contextContractViolation struct {
	Rule   contextContractRule
	Detail string
}

// enforceContextContract checks the assembled messages against the content contract, repairs
// orphaned tool-call pairings (provider-fatal, and never the right thing to ship), and returns
// the messages to send together with every violation found — including the repaired one, so a
// repair is visible in recorded state rather than silently absorbed.
func enforceContextContract(messages []llm.Message, tools []llm.ToolDef) ([]llm.Message, []contextContractViolation) {
	var violations []contextContractViolation
	add := func(rule contextContractRule, detail string) {
		violations = append(violations, contextContractViolation{Rule: rule, Detail: detail})
	}

	// Which classes are present. ContextKind is already stamped on every message the builder
	// emits, so the contract reads the labels the assembly already applied rather than
	// re-deriving intent from message roles.
	var hasCurrentUser, hasSystem bool
	for _, m := range messages {
		switch m.ContextKind {
		case llm.ContextKindCurrentUser:
			hasCurrentUser = true
		case llm.ContextKindSystem:
			hasSystem = true
		}
	}
	if !hasCurrentUser {
		// A turn with no user message at all is legitimate (a self-generated cron run whose task
		// arrives as the first user message is not one of these, but an internal re-entry can be),
		// so only flag it when the request plainly contains a conversation.
		for _, m := range messages {
			if m.Role == "user" || m.Role == "assistant" {
				add(ruleCurrentUserPresent, "the request carries conversation but no message tagged current_user")
				break
			}
		}
	}
	if !hasSystem {
		add(ruleSystemPresent, "no system-kind message: the turn would be served with no identity or rules")
	}

	// Tool-call pairing. Collect the call ids the assistant issued and the ids the tool messages
	// answer, then drop whichever side has no partner.
	issued := map[string]struct{}{}
	answered := map[string]struct{}{}
	for _, m := range messages {
		for _, tc := range m.ToolCalls {
			issued[tc.ID] = struct{}{}
		}
		if m.Role == "tool" && m.ToolCallID != "" {
			answered[m.ToolCallID] = struct{}{}
		}
	}
	orphanResults, orphanCalls := 0, 0
	for id := range answered {
		if _, ok := issued[id]; !ok {
			orphanResults++
		}
	}
	for id := range issued {
		if _, ok := answered[id]; !ok {
			orphanCalls++
		}
	}

	if orphanResults > 0 || orphanCalls > 0 {
		messages = repairToolCallPairing(messages, issued, answered)
		add(ruleToolCallsPaired, strconv.Itoa(orphanResults)+" tool result(s) with no call and "+
			strconv.Itoa(orphanCalls)+" call(s) with no result; removed so the provider does not reject the request")
	}

	if len(issued) > 0 && len(tools) == 0 {
		add(ruleToolsDeclaredWhenUsed, "the request shows tool calls but declares no tools")
	}

	return messages, violations
}

// repairToolCallPairing removes messages that would leave a tool_call or a tool result unpartnered.
// An assistant message that loses ALL of its calls keeps its text: the reasoning is still what the
// turn thought, and dropping it would erase a step from the trail.
func repairToolCallPairing(messages []llm.Message, issued, answered map[string]struct{}) []llm.Message {
	out := make([]llm.Message, 0, len(messages))
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID != "" {
			if _, ok := issued[m.ToolCallID]; !ok {
				continue
			}
		}
		if len(m.ToolCalls) > 0 {
			kept := make([]llm.ToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				if _, ok := answered[tc.ID]; ok {
					kept = append(kept, tc)
				}
			}
			if len(kept) == 0 && strings.TrimSpace(m.Content) == "" {
				continue
			}
			m.ToolCalls = kept
		}
		out = append(out, m)
	}
	return out
}

// logContextContract emits any violation at warn level. It is deliberately loud and deliberately
// not fatal: a degraded request that says what is wrong with it can be diagnosed from recorded
// state, whereas a refused turn just looks like a broken agent.
func logContextContract(violations []contextContractViolation) {
	for _, v := range violations {
		log.Warn().
			Str("rule", string(v.Rule)).
			Str("detail", v.Detail).
			Msg("context content contract violated: the assembled request is within its size budget but is missing or malforming content the turn requires")
	}
}
