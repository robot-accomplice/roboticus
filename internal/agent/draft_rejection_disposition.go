// Code organization: part of package agent, split from draft_answer_judge.go (~500-line cap).
//
// WHAT WAS DONE ABOUT A REJECTED DRAFT, and the prose that reports it. The two live together
// because they must never disagree.

package agent

// draftDisposition names what the loop DID about a draft the answer judge rejected. It is a
// CLOSED set of typed constants, not a free-form string, because the RCA event's human-readable
// prose is derived from it.
//
// WHY. The event's summary and detail were once fixed text that said the draft "was not committed"
// and "was discarded and the loop retried with tools still live". That was true of the single call
// site that existed when it was written. Three later call sites SHIP the rejected draft as the
// turn's answer, and they recorded the same two sentences next to a disposition field saying
// shipped, so anyone reconstructing the turn from recorded diagnostics was told the opposite of
// what happened. A string parameter could not prevent that; a closed set plus a narrative per
// member can, and the suite asserts every member carries one.
type draftDisposition string

const (
	// dispositionRetriedWithToolsLive: the draft was discarded and the loop took another pass.
	dispositionRetriedWithToolsLive draftDisposition = "retried_with_tools_live"
	// dispositionSelfAdjudicatedRetryExhausted: a self-adjudicating judge rejected the draft after
	// this turn's one recovery pass was already spent, so the loop stopped retrying and kept the
	// draft as the turn's candidate answer.
	dispositionSelfAdjudicatedRetryExhausted draftDisposition = "self_adjudicated_retry_exhausted"
	// dispositionShippedUnsupportedNoEvidence: the draft was returned as the turn's answer because
	// nothing existed to replace it with.
	dispositionShippedUnsupportedNoEvidence draftDisposition = "shipped_unsupported_no_evidence"
	// dispositionWithheldStalePriorTurnContent: the only available text belonged to an earlier
	// turn, so it was withheld and the honest limitation shipped instead.
	dispositionWithheldStalePriorTurnContent draftDisposition = "withheld_stale_prior_turn_content"
	// dispositionReplacedByToolEvidence: the answer was synthesized from this turn's readable tool
	// results instead.
	dispositionReplacedByToolEvidence draftDisposition = "replaced_by_tool_evidence"
	// dispositionReplacedByHonestLimitation: the tool evidence could not be synthesized, so the
	// framework's honest limitation notice shipped instead.
	dispositionReplacedByHonestLimitation draftDisposition = "replaced_by_honest_limitation"
	// dispositionReplacedByApprovalRefusal: a gated tool call in this turn was denied or timed out
	// awaiting operator approval, so the reply states that refusal instead of the draft.
	dispositionReplacedByApprovalRefusal draftDisposition = "replaced_by_approval_refusal"
)

// draftRejectionNarrative is the operator-facing account of one disposition: the event summary and
// the longer detail behind it.
type draftRejectionNarrative struct {
	summary string
	detail  string
}

// draftRejectionNarratives states, for every disposition, what the recorded event says happened.
// Each entry must describe the SAME outcome its disposition names: shipped means shipped, and only
// the discard paths may say discarded.
var draftRejectionNarratives = map[draftDisposition]draftRejectionNarrative{
	dispositionRetriedWithToolsLive: {
		summary: "draft was not a substantive answer and was not committed",
		detail: "The answer judge was asked whether this draft answers the request. It did not, so the draft was " +
			"discarded and the loop retried with tools still live rather than shipping it.",
	},
	dispositionSelfAdjudicatedRetryExhausted: {
		summary: "draft was rejected by a self-adjudicating judge after this turn's one recovery pass was spent",
		detail: "The judge ran on the route that produced the draft, so its verdict is not an independent check. " +
			"This turn had already spent its single recovery retry, so the loop stopped retrying and kept the " +
			"draft as the turn's candidate answer for the terminal path to decide about. It was not committed as " +
			"an assistant message here.",
	},
	dispositionShippedUnsupportedNoEvidence: {
		summary: "draft was rejected as an answer and SHIPPED anyway as the turn's committed answer",
		detail: "The answer judge rejected this draft and the turn held nothing to replace it with: no readable " +
			"tool evidence to synthesize from and no other candidate. Substituting canned text would trade a " +
			"possibly correct answer for a certainly empty one, so the draft was returned as the turn's answer " +
			"with the doubt recorded here.",
	},
	dispositionWithheldStalePriorTurnContent: {
		summary: "content carried over from an earlier turn was withheld rather than shipped as this turn's answer",
		detail: "The only assistant text available belonged to a previous turn, and a stale echo is " +
			"indistinguishable from a real answer once delivered. It was withheld and the framework's honest " +
			"limitation notice shipped instead.",
	},
	dispositionReplacedByToolEvidence: {
		summary: "draft was rejected as an answer and replaced by a synthesis of this turn's tool evidence",
		detail: "The answer judge rejected this draft and the turn held readable tool results, so the answer was " +
			"synthesized from that evidence and the draft was not shipped.",
	},
	dispositionReplacedByHonestLimitation: {
		summary: "draft was rejected as an answer and replaced by the framework's honest limitation notice",
		detail: "The answer judge rejected this draft and this turn's tool evidence could not be synthesized into " +
			"a usable answer, so the framework reported the limitation instead of shipping the draft.",
	},
	dispositionReplacedByApprovalRefusal: {
		summary: "draft was rejected as an answer and replaced by a statement that a gated tool call was not approved",
		detail: "A gated tool call in this turn was denied or timed out awaiting operator approval, so it did not run. " +
			"The reply states that fact, built from the recorded gate decision, instead of shipping the draft or a " +
			"generic limitation notice.",
	},
}

// narrativeFor returns the account recorded for a disposition. An unregistered disposition reports
// exactly that rather than borrowing another outcome's prose: an RCA reader is owed "unknown" over
// a confident sentence about the wrong thing. draftRejectionNarratives covers the closed set, and
// TestDraftRejectionNarratives_CoverEveryDisposition keeps it that way.
func narrativeFor(disposition draftDisposition) draftRejectionNarrative {
	if n, ok := draftRejectionNarratives[disposition]; ok {
		return n
	}
	return draftRejectionNarrative{
		summary: "draft was rejected as an answer; what the loop did with it is not described",
		detail: "The answer judge rejected this draft. The disposition recorded alongside this event has no " +
			"registered account, so what happened to the draft must be read from the disposition field and the " +
			"code path that set it, not from this sentence.",
	}
}
