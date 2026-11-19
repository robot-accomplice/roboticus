// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"strings"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
)

func (l *Loop) finalizeContent(ctx context.Context, session *Session) string {
	// THIS TURN's answer, never an earlier one. LastAssistantContent() is turn-agnostic, so when
	// every draft this turn was rejected and none committed, it returned the PREVIOUS turn's reply
	// and that shipped as the answer: recorded 2026-08-12, a request for a stored codename answered
	// "4." from the preceding "what is 2+2?". A stale echo is worse than an honest limitation --
	// it is indistinguishable from a real answer.
	content := session.AssistantContentForCurrentTurn()
	// A draft the judge rejected on QUALITY is still THIS turn's own text, and when nothing was
	// committed and no tool ran it is the only candidate answer that exists. The standing policy for
	// an unsupported draft with no evidence to replace it is below: SHIP it, because substituting
	// canned text trades a possibly-good answer for a certainly-empty one on a judge's say-so. That
	// policy was unreachable from here -- think discards a rejected draft, so a turn whose every
	// draft was rejected arrived with nothing and fell through to the canned line (recorded
	// 2026-08-12: a correct greeting, and a correct "Two." to a prompt that demanded one word, both
	// replaced by "I wasn't able to produce an answer"). The judge does not have to be WRONG for
	// this to bite; it only has to be wrong once.
	//
	// Scaffolding never arrives here: rememberRejectedDraft retains QUALITY rejections only, and an
	// unclassified verdict fails closed to the honest limitation below.
	//
	// Ordered before the stale-echo check on purpose: this turn's rejected draft outranks the
	// previous turn's answer, and it is also the only candidate on a FIRST turn, where the check
	// below does not fire and the turn would otherwise finalize empty.
	if strings.TrimSpace(content) == "" && toolResultCount(session) == 0 {
		if draft := l.lastRejectedDraft(); strings.TrimSpace(draft) != "" {
			l.recordDraftRejectedAsAnswer(ctx, session, 0, draft, dispositionShippedUnsupportedNoEvidence)
			return draft
		}
	}
	if strings.TrimSpace(content) == "" && strings.TrimSpace(session.LastAssistantContent()) != "" &&
		toolResultCount(session) == 0 {
		l.recordDraftRejectedAsAnswer(ctx, session, 0, session.LastAssistantContent(), dispositionWithheldStalePriorTurnContent)
		session.MarkAnswerFrameworkAuthored()
		return noAnswerProducedFallback
	}
	// A terminal answer that is empty OR raw machine noise (browser snapshots,
	// transport status, accessibility-tree refs, a bare `From <url>: <thin>` echo)
	// must not ship: it once surfaced a `### Ran Playwright code … [ref=e2]`
	// snapshot as a geopolitical sitrep. Prefer a synthesis from the readable tool
	// evidence; if none is readable, report the limitation honestly.
	unreadable := strings.TrimSpace(content) == "" || agenttools.ToolOutputLacksReadableContent(content)

	// EVERY terminal path funnels through here, and four of the five -- deadline, think max-turns,
	// max-turns and idle -- return whatever the last assistant message happens to be, with no phase
	// having ever asked whether it answers the request. Turn 054fe3b7 reached the operator through
	// an exit of exactly that shape: readable prose, so the check above passes it, describing a tool
	// call the model never made. So the question is asked HERE, once, on behalf of all of them.
	//
	// Unlike the same question in think, evidence is no excuse (see draftMayStandAsAnswer) and there
	// is no retry left to take: the loop is already terminating.
	unsupported := !unreadable && !l.answerMayStand(ctx, session, content)

	if unreadable || unsupported {
		// A gate refusal is the key fact of the turn: the operator must learn which call waits on
		// them. It outranks synthesis of other evidence and the generic limitation notice.
		if refusals := l.approvalRefusalsThisTurn(); len(refusals) > 0 {
			if strings.TrimSpace(content) != "" {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByApprovalRefusal)
			}
			session.MarkAnswerFrameworkAuthored()
			return describeApprovalRefusals(refusals)
		}
		if synth := l.synthesizeFromToolResults(session); strings.TrimSpace(synth) != "" &&
			!agenttools.ToolOutputLacksReadableContent(synth) {
			if unsupported {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByToolEvidence)
			}
			return synth
		}
		if toolResultCount(session) > 0 {
			// Reaching here means synthesis produced NOTHING USABLE: the branch above already
			// declined, and it ships whenever there is readable evidence. So this turn is in the
			// same state as one that ran no tools at all -- there is nothing to replace the draft
			// with -- and a retained candidate outranks canned text for the same reason it does
			// below.
			//
			// The count was a PROXY for "something exists to replace the draft with", and it was
			// wrong: on the 2026-08-12 release soak, burst-1 answered "What is 2+2? One word." with
			// "The answer is two.", the self-adjudicating judge rejected it, ONE unreadable tool
			// result was enough to take this branch, and the operator received "I reached the
			// sources but couldn't extract readable content from them" -- a notice that is not just
			// a non-answer but FALSE about the turn, which did no sourcing at all. That single turn
			// failed the release gate.
			//
			// The fabrication guard is unaffected: it lives in the branch above, where readable
			// evidence wins outright (turn 054fe3b7 had sixteen readable tool results).
			if draft := l.lastRejectedDraft(); strings.TrimSpace(draft) != "" {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, draft, dispositionShippedUnsupportedNoEvidence)
				return draft
			}
			if unsupported {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByHonestLimitation)
			}
			session.MarkAnswerFrameworkAuthored()
			return unsynthesizableEvidenceFallback
		}
	}
	if unsupported {
		// Nothing to replace it with. The draft SHIPS -- deliberately, and loudly.
		//
		// The alternative was measured and rejected: the weak_model_floor guard rewrote turns like
		// this into an honest blocker and was removed after it was found destroying correct answers
		// (see the note in draftWarrantsConstrainedRouter). With no tool evidence to synthesize
		// from, substituting canned text would trade a possibly-good answer for a certainly-empty
		// one on nothing more than a judge's say-so.
		//
		// Shipping it is therefore right, and hiding the doubt is not: this is recorded, and the
		// operator-visible marking at finalization is what keeps it from being a silent pass.
		l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionShippedUnsupportedNoEvidence)
	}
	// A readable answer stands, but it must not hide a gate refusal: the model's own prose may omit
	// it (a reflection pass answered "done" over a timed-out call). The statement comes from the
	// gate's record, never from the answer's text, so it is appended even if the prose repeats it.
	if refusals := l.approvalRefusalsThisTurn(); len(refusals) > 0 {
		return content + "\n\n" + describeApprovalRefusals(refusals)
	}
	return content
}

// recordTerminalSelection is RCA instrumentation (Rule 14): it records exactly
// what content a terminal loop path returned, from which selection source, and
// how that compares to the last committed assistant message (phase + snippet).
// This is the diagnostic that pins the geopolitical_sitrep class of defect —
// "the loop returned a stale fragment instead of the reflect synthesis" — by
// making the swap visible: if reflection_finalized committed a good answer but
// this event shows a different selected_head, the divergence is captured.
func (l *Loop) recordTerminalSelection(ctx context.Context, session *Session, selected, source string) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	assistantCount := 0
	for _, m := range session.Messages() {
		if m.Role == "assistant" {
			assistantCount++
		}
	}
	last := session.LastAssistantContent()
	obs.RecordEvent("loop_terminal_selection", "ok",
		"react loop selected terminal content",
		"The ReAct loop reached a terminal state and selected the content to return for the turn.",
		map[string]any{
			"source":               source,
			"selected_len":         len(selected),
			"selected_head":        loopContentSnippet(selected, 200),
			"last_assistant_phase": session.LastAssistantPhase(),
			"last_assistant_head":  loopContentSnippet(last, 200),
			"assistant_msg_count":  assistantCount,
			"selection_diverged":   strings.TrimSpace(selected) != strings.TrimSpace(last),
		})
}

// synthesizeFromToolResults creates a response summary when the LLM returns
// empty after tool execution. Matches Rust's fallback synthesis.
func (l *Loop) synthesizeFromToolResults(session *Session) string {
	msgs := session.Messages()
	var toolMsgs []llm.Message
	for i := len(msgs) - 1; i >= 0 && len(toolMsgs) < 5; i-- {
		if msgs[i].Role == "tool" {
			toolMsgs = append(toolMsgs, msgs[i])
		}
	}
	if len(toolMsgs) == 0 {
		// Nothing was executed, so there is nothing to synthesize FROM. Returning the last
		// assistant message here made finalizeContent's "replace the unsupported draft" arm hand
		// back the very draft it had just rejected, and record the disposition
		// "replaced_by_tool_evidence" while tool_results was 0 -- the fail-closed contract defeated,
		// and the RCA trail asserting a replacement that never happened (2026-08-12 soak).
		return ""
	}
	for i, j := 0, len(toolMsgs)-1; i < j; i, j = i+1, j-1 {
		toolMsgs[i], toolMsgs[j] = toolMsgs[j], toolMsgs[i]
	}
	if blocker := synthesizeArtifactWriteBlock(toolMsgs); blocker != "" {
		return blocker
	}
	toolResults := make([]string, 0, len(toolMsgs))
	for _, msg := range toolMsgs {
		// A FAILED call is not evidence. Synthesis reports what the tools OBSERVED, and a call that
		// errored observed nothing -- so joining its output builds an answer out of machine noise,
		// on the branch that OUTRANKS the model's own draft.
		//
		// RECORDED (release soak 2026-08-13, session 611c62e1): "what default quality threshold
		// should count as pass for benchmark rows?" was answered "no files matched / no files
		// matched / Error: error: invalid glob pattern: pattern is required". Every filter below
		// passed it, because they judge APPEARANCE and an error string reads as text.
		//
		// Read AFTER synthesizeArtifactWriteBlock, never before: that path turns a failed WRITE into
		// an honest operator-facing blocker and legitimately needs the failures, which is what an
		// earlier version of this filter broke.
		//
		// ToolFailed is the executor's own verdict, and its doc states why it exists: "so downstream
		// consumers read the call outcome instead of re-deriving it from the output text". Matching
		// "Error:" here would BE that re-derivation, and would break the day a tool rephrased itself.
		if msg.ToolFailed {
			continue
		}
		summary := msg.Content
		// The agent describing its own machinery is not an answer to the user's question. A
		// capability-inventory result ("Not in the catalog: X. Check the tool catalog for exact
		// names.") is an instruction addressed to the MODEL, and a memory recall is the memory
		// subsystem narrating itself. Both are readable prose and neither is serialized, so both
		// filters below pass them, and a degraded turn that produced no answer shipped them JOINED
		// as its reply (2026-08-02 soak, web_capability_truth). Dropped first so it cannot ride
		// along behind a genuine result either -- the readable item at the front laundering the
		// scaffold behind it is the KOP-150 (#387) shape.
		if agenttools.DescribesAgentItself(msg.Name) {
			continue
		}
		// FAIL CLOSED ON AN UNCLASSIFIED TOOL. Every filter here excludes self-describing
		// tools BY NAME, so the enumeration only holds while someone remembers to add each
		// new tool to it -- and it did not hold: get_tool_list, the sibling of the
		// classified request_tools, was classified nowhere, fell through to
		// OperationUnknown, and was therefore invisible to DescribesAgentItself. Its
		// output was joined into a user's answer.
		//
		// This branch OUTRANKS the model's own draft, so "not on the deny list" is the
		// wrong default for it. Requiring a positive classification means an unclassified
		// tool contributes nothing and the honest no-answer fallback runs instead, which
		// is recoverable; shipping the agent's own machinery as the answer is not, because
		// it is then stored and summarised into the session's topic history as the OUTCOME
		// of the turn, and every later turn is taught that noise was the answer.
		if agenttools.OperationClassForName(msg.Name) == agenttools.OperationUnknown {
			continue
		}
		// Memory output keeps its values and loses its narration (see StripMemoryRecallEnvelope).
		if agenttools.OperationClassForName(msg.Name) == agenttools.OperationMemoryRead {
			summary = agenttools.StripMemoryRecallEnvelope(summary)
			if strings.TrimSpace(summary) == "" {
				continue
			}
		}
		// Skip machine noise (transport status, Playwright code/snapshot echoes,
		// accessibility-tree refs): dumping it verbatim once shipped a raw
		// `### Ran Playwright code … [ref=e2]` snapshot as a geopolitical sitrep.
		if agenttools.ToolOutputLacksReadableContent(summary) {
			continue
		}
		// A serialized payload is not prose and must never be joined into a user-facing answer,
		// even though it reads as "content" to the check above. browser_tabs returns
		// `{"tabs":[{"index":0,"url":...}]}` and read_page has returned a whole result envelope;
		// both passed that filter and were concatenated straight into a turn's answer alongside
		// genuine text, so the readable item at the front laundered the machine payload behind it
		// (KOP-150 (#387)). Judged on the opening character, which is stable across every serialization a
		// tool might adopt, and cheap enough to apply to each item rather than to the joined blob.
		if isSerializedToolPayload(summary) {
			continue
		}
		if len(summary) > 200 {
			summary = summary[:200] + "..."
		}
		toolResults = append(toolResults, summary)
	}
	var sb strings.Builder
	for _, r := range toolResults {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(r)
	}
	return sb.String()
}

// isSerializedToolPayload reports whether a tool's output is a machine-serialized structure rather
// than something a person would read.
//
// Deliberately narrow: it judges the opening character, so prose that merely mentions a brace is
// unaffected, and a payload truncated anywhere is still recognised. It is applied per tool result,
// before the join, because the failure it prevents is exactly a readable item at the front of the
// concatenation making an unreadable one behind it look acceptable.
func isSerializedToolPayload(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	return trimmed[0] == '{' || trimmed[0] == '['
}

// unsynthesizableEvidenceFallback is the honest-limitation answer used when a
// tool-using turn gathered only non-prose machine output (browser snapshots,
// transport status) that cannot be synthesized. It is phrased so downstream
// honest-refusal acceptance recognizes it as a grounded non-answer rather than a
// fabrication.
//
// IT MAY ONLY SAY WHAT THE FRAMEWORK KNOWS. It previously opened "I reached the sources", which
// asserts an activity this path cannot vouch for: it fires for ANY unsynthesizable tool output, and
// twice in the 2026-08-13 release soak it answered turns that touched no source at all -- "What is
// 2+2? One word." and a continuity question about topic interruption. A notice that states something
// untrue about the turn is worse than a non-answer: it sends the operator hunting a source problem
// that never existed, and it corrupts every RCA that later reads the transcript.
//
// "can't give a grounded answer" is load-bearing beyond the prose: it is the degradation marker
// scripts/run-answer-fidelity-live-soak.py forbids in a final answer (CANNED_MARKERS), so removing
// it would silently blind that gate. Pinned by TestUnsynthesizableFallback_DoesNotClaimToHaveReachedSources.
const unsynthesizableEvidenceFallback = "The tools I ran didn't return anything I could build an answer from, so I can't give a grounded answer here. Try rephrasing, or tell me exactly where to look."

// noAnswerProducedFallback is what a turn says when it committed no answer of its own and ran no
// tools to synthesize one from. The alternative is the recorded defect: silently returning the
// PREVIOUS turn's reply, which the operator cannot tell from a real answer.
const noAnswerProducedFallback = "I wasn't able to produce an answer for that on this attempt. Please ask again, or rephrase it."

func synthesizeArtifactWriteBlock(toolMsgs []llm.Message) string {
	if len(toolMsgs) == 0 {
		return ""
	}
	var reasons []string
	sawArtifactFailure := false
	sawArtifactSuccess := false
	for _, msg := range toolMsgs {
		if !agenttools.WritesPersistentArtifact(strings.TrimSpace(msg.Name)) {
			continue
		}
		content := strings.TrimSpace(msg.Content)
		if strings.HasPrefix(content, "Error:") {
			sawArtifactFailure = true
			reason := strings.TrimSpace(strings.TrimPrefix(content, "Error:"))
			reason = strings.TrimSpace(strings.TrimPrefix(reason, "error:"))
			if reason != "" {
				reasons = append(reasons, reason)
			}
			continue
		}
		sawArtifactSuccess = true
	}
	if !sawArtifactFailure || sawArtifactSuccess {
		return ""
	}
	reason := "the write tool reported a concrete blocker"
	if len(reasons) > 0 {
		reason = reasons[0]
	}
	return fmt.Sprintf("The requested artifact could not be created because %s. No verified write was completed.", reason)
}

func (l *Loop) synthesizeDeterministicPostToolFinalization(session *Session) string {
	if session == nil || toolResultCount(session) == 0 {
		return ""
	}
	prompt := lastUserContent(session)
	if prompt == "" {
		return ""
	}
	if content := synthesizeFileExistenceResult(prompt, session.Messages()); content != "" {
		return content
	}
	if content := synthesizeMemoryIntakeDispositionResult(prompt, session.Messages()); content != "" {
		return content
	}
	if content := synthesizeProactiveActionNoEvidenceResult(prompt, session.Messages()); content != "" {
		return content
	}
	if content := synthesizeInspectionConfirmationResult(prompt, session.Messages()); content != "" {
		return content
	}
	return ""
}

func (l *Loop) synthesizeDeterministicPreModelFinalization(session *Session) string {
	if session == nil || toolResultCount(session) == 0 {
		return ""
	}
	prompt := lastUserContent(session)
	if prompt == "" {
		return ""
	}
	return synthesizeInspectionSelectionResult(prompt, session.Messages())
}

func lastUserContent(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}
