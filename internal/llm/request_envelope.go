// Code organization: part of package llm. The STRUCTURE of an assembled request, recorded when
// the framework builds one a provider rejects.
package llm

import (
	"strings"

	"github.com/rs/zerolog/log"
)

// requestEnvelope is the shape of an assembled request: enough to reconstruct WHY a provider
// rejected it, without carrying what it said.
//
// Why this exists. On 2026-08-17 a soak stage failed on a moonshot 400 -- "tool_call_ids did not
// have response messages: recall_memory:2" -- and the cause could not be determined afterwards,
// because nothing recorded the request the framework had actually assembled. pipeline_traces
// captures pre-inference stages only; no stage carried the outbound messages. The framework
// detected its own contract error, logged that it had built an invalid request, and then discarded
// the only evidence of what it built. A failure surface with no recorded state is incomplete work.
//
// CONTENT IS DELIBERATELY NOT CAPTURED, only its length. Message content carries the user's own
// words and any tool output, and this record exists to be read from logs and diagnostics during
// triage. Request VALIDITY is decided by structure -- roles, ordering, and tool-call pairing -- so
// the structure is the exact evidence for this class of defect, and the content would be an
// unnecessary disclosure.
type requestEnvelope struct {
	MessageCount int               `json:"message_count"`
	Messages     []envelopeMessage `json:"messages"`
	// UnansweredCalls are tool_call ids issued by an assistant message with no matching tool
	// result. This is the exact condition an OpenAI-compatible provider rejects the request for.
	UnansweredCalls []string `json:"unanswered_calls,omitempty"`
	// UnmatchedResults are tool results whose call is absent -- the mirror failure, equally invalid.
	UnmatchedResults []string `json:"unmatched_results,omitempty"`
	// ResultBeforeCall are ids whose result appears EARLIER in the list than the call it answers.
	// The pair exists, so a set-based pairing check passes, but the provider still rejects it: the
	// contract is that a tool message FOLLOWS the assistant message that called it.
	ResultBeforeCall []string `json:"result_before_call,omitempty"`
}

type envelopeMessage struct {
	Index       int      `json:"i"`
	Role        string   `json:"role"`
	ToolCalls   []string `json:"tool_calls,omitempty"`
	ToolCallID  string   `json:"tool_call_id,omitempty"`
	ContentLen  int      `json:"content_len"`
	ContextKind string   `json:"context_kind,omitempty"`
}

// describeRequestEnvelope records the assembled request's structure and the three ways its
// tool-call pairing can be invalid. It allocates in proportion to the message count and reads no
// content, so it is cheap enough to run on a failure path without weighing the turn down.
func describeRequestEnvelope(messages []Message) requestEnvelope {
	env := requestEnvelope{MessageCount: len(messages), Messages: make([]envelopeMessage, 0, len(messages))}

	callIndex := map[string]int{}   // id -> index of the assistant message issuing it
	resultIndex := map[string]int{} // id -> index of the tool message answering it

	for i, m := range messages {
		em := envelopeMessage{
			Index:       i,
			Role:        m.Role,
			ToolCallID:  m.ToolCallID,
			ContentLen:  len(m.Content),
			ContextKind: string(m.ContextKind),
		}
		for _, tc := range m.ToolCalls {
			em.ToolCalls = append(em.ToolCalls, tc.ID)
			if _, seen := callIndex[tc.ID]; !seen {
				callIndex[tc.ID] = i
			}
		}
		if m.Role == "tool" && m.ToolCallID != "" {
			if _, seen := resultIndex[m.ToolCallID]; !seen {
				resultIndex[m.ToolCallID] = i
			}
		}
		env.Messages = append(env.Messages, em)
	}

	for id, at := range callIndex {
		resAt, answered := resultIndex[id]
		if !answered {
			env.UnansweredCalls = append(env.UnansweredCalls, id)
			continue
		}
		if resAt < at {
			env.ResultBeforeCall = append(env.ResultBeforeCall, id)
		}
	}
	for id := range resultIndex {
		if _, issued := callIndex[id]; !issued {
			env.UnmatchedResults = append(env.UnmatchedResults, id)
		}
	}
	sortIDs(env.UnansweredCalls)
	sortIDs(env.UnmatchedResults)
	sortIDs(env.ResultBeforeCall)
	return env
}

// WellFormed reports whether the pairing contract holds. A false result means the request is one
// a provider is entitled to reject, whatever else is true of it.
func (e requestEnvelope) WellFormed() bool {
	return len(e.UnansweredCalls) == 0 && len(e.UnmatchedResults) == 0 && len(e.ResultBeforeCall) == 0
}

// sortIDs keeps the recorded id lists stable so two captures of the same defect compare equal.
func sortIDs(ids []string) {
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && strings.Compare(ids[j-1], ids[j]) > 0; j-- {
			ids[j-1], ids[j] = ids[j], ids[j-1]
		}
	}
}

// logFrameworkContractError records the request STRUCTURE alongside a provider's rejection of it.
//
// The framework already knew it had built an invalid request here -- it says so -- and then threw
// away the request. That left a class of defect undiagnosable after the fact: a moonshot 400
// naming an unanswered tool_call id could not be traced to the assembly that produced it, because
// no stage captured the outbound messages. The envelope is emitted at ERROR alongside the
// rejection so the two are always read together, and the soak's retained server log carries it.
func logFrameworkContractError(err error, provider, model string, messages []Message) {
	env := describeRequestEnvelope(messages)
	log.Error().Err(err).
		Str("llm", provider+"/"+model).Str("provider", provider).Str("model", model).
		Int("message_count", env.MessageCount).
		Bool("request_well_formed", env.WellFormed()).
		Strs("unanswered_tool_calls", env.UnansweredCalls).
		Strs("unmatched_tool_results", env.UnmatchedResults).
		Strs("tool_result_before_call", env.ResultBeforeCall).
		Interface("request_envelope", env.Messages).
		Msg("framework contract error (invalid request the framework built): provider is healthy; breaker NOT tripped, fix the request shape")
}
