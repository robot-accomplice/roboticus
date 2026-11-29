// Code organization: part of package agent, split by responsibility (~500-line cap).
//
// WHAT WAS DONE ABOUT A DRAFT THE FINALIZER DID NOT SHIP, and the prose that reports it. The two
// live together because they must never disagree.

package agent

// draftDisposition names what the loop DID about a draft it did not ship as the turn's answer. It
// is a CLOSED set of typed constants, not a free-form string, because the RCA event's
// human-readable prose is derived from it.
//
// WHY. The event's summary and detail were once fixed text that said the draft "was not committed"
// and "was discarded and the loop retried with tools still live". That was true of the single call
// site that existed when it was written. Later call sites did something else and recorded the same
// two sentences, so anyone reconstructing the turn from recorded diagnostics was told the opposite
// of what happened. A string parameter could not prevent that; a closed set plus a narrative per
// member can, and the suite asserts every member carries one.
//
// Three members were deleted with the answer judges: retried_with_tools_live,
// self_adjudicated_retry_exhausted and shipped_unsupported_no_evidence. The first two named
// think-path outcomes and went with the per-turn judges. The third named the terminal-exit
// judge's only remaining outcome, and went with that judge on 2026-11-24: see loop_finalize.go
// for the measurement that removed it. No phase now asks a model anything about a draft.
type draftDisposition string

const (
	// dispositionWithheldStalePriorTurnContent: the only available text belonged to an earlier
	// turn, so it was withheld and the honest limitation shipped instead.
	dispositionWithheldStalePriorTurnContent draftDisposition = "withheld_stale_prior_turn_content"
	// dispositionReplacedByToolEvidence: the answer was synthesized from this turn's readable tool
	// results instead.
	dispositionReplacedByToolEvidence draftDisposition = "replaced_by_tool_evidence"
	// dispositionReplacedByHonestLimitation: the tool evidence could not be synthesized, so the
	// framework's honest limitation notice shipped instead.
	dispositionReplacedByHonestLimitation draftDisposition = "replaced_by_honest_limitation"
	// dispositionReplacedByToolRefusal: the framework refused a tool call in this turn (the approval
	// gate denied it or timed out, or a policy denial ended the tool path), so the reply states that
	// refusal instead of the draft.
	dispositionReplacedByToolRefusal draftDisposition = "replaced_by_tool_refusal"
	// dispositionReplacedByWebSourceFailure: every web-read result this turn carried a non-success
	// status from the source, so the reply states which hosts answered what, built from the record.
	dispositionReplacedByWebSourceFailure draftDisposition = "replaced_by_web_source_failure"
	// dispositionRetriedReplayTranscript: the think-phase draft was the engine's tool-history replay
	// grammar with no real tool call, so it was not persisted and the turn thought again.
	dispositionRetriedReplayTranscript draftDisposition = "retried_replay_transcript"
)

// draftRejectionNarrative is the operator-facing account of one disposition: the event summary and
// the longer detail behind it.
type draftRejectionNarrative struct {
	summary string
	detail  string
}

// draftRejectionNarratives states, for every disposition, what the recorded event says happened.
// Each entry must describe the SAME outcome its disposition names.
var draftRejectionNarratives = map[draftDisposition]draftRejectionNarrative{
	dispositionWithheldStalePriorTurnContent: {
		summary: "content carried over from an earlier turn was withheld rather than shipped as this turn's answer",
		detail: "The only assistant text available belonged to a previous turn, and a stale echo is " +
			"indistinguishable from a real answer once delivered. It was withheld and the framework's honest " +
			"limitation notice shipped instead.",
	},
	dispositionReplacedByToolEvidence: {
		summary: "draft was unreadable as an answer and replaced by a synthesis of this turn's tool evidence",
		detail: "The draft held no readable content, and the turn held readable tool results, so the answer was " +
			"synthesized from that evidence and the draft was not shipped.",
	},
	dispositionReplacedByHonestLimitation: {
		summary: "draft was unreadable as an answer and replaced by the framework's honest limitation notice",
		detail: "The draft held no readable content, and this turn's tool evidence could not be synthesized into " +
			"a usable answer, so the framework reported the limitation instead of shipping the draft.",
	},
	dispositionReplacedByToolRefusal: {
		summary: "draft was replaced by a statement that a tool call was refused",
		detail: "A tool call in this turn did not run: the approval gate denied it or timed out, or a policy denial " +
			"that no retry can pass ended the tool path. The reply states that fact, built from the recorded decision, " +
			"instead of shipping the draft or a " +
			"generic limitation notice.",
	},
	dispositionReplacedByWebSourceFailure: {
		summary: "draft was replaced by a statement of which web sources failed and with what status",
		detail: "The draft held no readable content, and this turn's web reads all failed at the source. The reply " +
			"names the hosts and the statuses they returned, taken from the recorded tool results, so the reader " +
			"learns what to fix instead of reading a generic limitation notice or the engine's own fetch transcript.",
	},
	dispositionRetriedReplayTranscript: {
		summary: "draft echoed the tool-history replay format instead of calling a tool; it was not kept and the turn retried",
		detail: "The model wrote the engine's own tool-call replay lines as its reply and made no tool call. That text " +
			"describes a call that never ran, so it was not added to the session. The loop thought again with tools " +
			"still live; the same-route no-progress detector bounds the retries.",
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
		summary: "draft was not shipped as the turn's answer; what the loop did with it is not described",
		detail: "The disposition recorded alongside this event has no registered account, so what happened to the " +
			"draft must be read from the disposition field and the code path that set it, not from this sentence.",
	}
}
