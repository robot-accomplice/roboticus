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
	// nothing committed this turn it returned the PREVIOUS turn's reply and that shipped as the
	// answer: recorded 2026-08-12, a request for a stored codename answered "4." from the
	// preceding "what is 2+2?". A stale echo is worse than an honest limitation -- it is
	// indistinguishable from a real answer.
	content := session.AssistantContentForCurrentTurn()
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
	//
	// The third arm is the model parroting THIS ENGINE's own tool-history replay format back at
	// the user (turn 054fe3b7). It was the one failure the deleted judge still caught here, so it
	// is recognised deterministically instead: see llm.IsProviderReplayTranscript.
	//
	// This check is DETERMINISTIC and costs nothing.
	unreadable := strings.TrimSpace(content) == "" ||
		agenttools.ToolOutputLacksReadableContent(content) ||
		llm.IsProviderReplayTranscript(content)
	//
	// THE ANSWER JUDGE THAT USED TO RUN HERE IS DELETED. It asked a second model whether the draft
	// answered the request, and it was removed on 2026-11-24 after the recorded soaks showed it
	// changing no delivered answer while costing roughly half of all inference.
	//
	// MEASURED, from ~3,100 draft_rejected_as_answer events across 15 behaviour soaks in
	// ~/kopos-tests. The share of rejections that actually substituted different content
	// (replaced_by_tool_evidence, replaced_by_honest_limitation) fell from 16% (2026-08-28) and 19%
	// (2026-09-15) to 3.0% (2026-10-04) and then to ZERO of 253 rejections (2026-10-22). Both
	// disposition constants existed in the tree on that date, so the zero is a measured absence.
	// Every one of those 253 rejections ended in a retry or in the model's own text shipping
	// unchanged. Cost on that run: 238 judge consultations against 510 total model attempts over 92
	// turns, about 2.6 judge calls per turn.
	//
	// WHAT IT REJECTED. Turn f57d16319fbd696241d14d3ea510159e produced "Good evening. How may I
	// assist you today?" at event 9, the judge rejected it, the loop advanced off a "churning"
	// route, spent its recovery pass, rejected it again, and SHIPPED THE SAME GREETING at event 22.
	// Four extra round trips, identical output. It also rejected a correct and complete tool
	// inventory answering "what tools do you have?".
	//
	// This is the same defect as the weak_model_floor guard removed on 2026-08-12 (see below), with
	// a measurement attached. Do not bring either back without evidence of the same kind.
	//
	// The check above is DETERMINISTIC and costs nothing, and it stays.

	if unreadable {
		// A refusal (approval gate or path-ending policy denial) is the key fact of the turn: the operator must learn which call waits on
		// them. It outranks synthesis of other evidence and the generic limitation notice.
		if refusals := l.refusalsThisTurn(); len(refusals) > 0 {
			if strings.TrimSpace(content) != "" {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByToolRefusal)
			}
			session.MarkAnswerFrameworkAuthored()
			return describeRefusals(refusals)
		}
		if synth := l.synthesizeFromToolResults(session); strings.TrimSpace(synth) != "" &&
			!agenttools.ToolOutputLacksReadableContent(synth) {
			if strings.TrimSpace(content) != "" {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByToolEvidence)
			}
			return synth
		}

		// NAME WHAT FAILED BEFORE FALLING BACK TO THE GENERIC NOTICE. Reaching here with web reads
		// that all failed at the source is the KOP-186 state: the model produced nothing and the
		// evidence filter correctly refused to hand the user the engine's own fetch transcript. The
		// honest answer is still not "nothing came back" -- the record holds which host returned
		// what, and a 401 tells the reader to supply a key, where a rephrase never will.
		//
		// This is NOT a canned template: every host and status in the sentence is read from this
		// turn's tool results, and the branch cannot fire without them.
		if blocker := describeWebSourceFailures(session); blocker != "" {
			if strings.TrimSpace(content) != "" {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByWebSourceFailure)
			}
			session.MarkAnswerFrameworkAuthored()
			return blocker
		}

		if toolResultCount(session) > 0 {
			// Synthesis produced NOTHING USABLE: the branch above ships whenever there is readable
			// evidence, so reaching here means there is none.
			if strings.TrimSpace(content) != "" {
				l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByHonestLimitation)
			}
			session.MarkAnswerFrameworkAuthored()
			return unsynthesizableEvidenceFallback
		}
	}
	// A readable answer stands, but it must not hide a refusal: the model's own prose may omit
	// it (a reflection pass answered "done" over a timed-out call). The statement comes from the
	// gate's record, never from the answer's text, so it is appended even if the prose repeats it.
	if refusals := l.refusalsThisTurn(); len(refusals) > 0 {
		return content + "\n\n" + describeRefusals(refusals)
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
		// A WEB-READ RESULT IS JUDGED ON ITS RESPONSE BODY, NOT ON THE HEADER THIS ENGINE WROTE
		// ABOVE IT. web.go composes every web result as `Source URL: <url>` then `HTTP <code>
		// <reason>` then the response. That grounding is readable prose that starts with a letter,
		// so BOTH content filters below are answered by the header on behalf of whatever follows --
		// the readable item at the front laundering the machine output behind it, the KOP-150
		// (#387) shape one layer further out.
		//
		// RECORDED (KOP-186, retained soak state, 2026-11-29): 46 turns delivered a web-read result
		// VERBATIM as the whole answer, five of them joined into one 964-character reply beginning
		// `Source URL: https://weatherapi.com/...`. 34 of the 46 carried HTTP 400, 401, 403 or 404;
		// the other 12 carried HTTP 200 and a raw `<!doctype html>` document. Not one was caught,
		// and every one of them passed on the strength of its first line.
		//
		// The status column cannot carry this: a 404 is a SUCCESSFUL fetch whose output states the
		// status, so ToolFailed is false and the "a failed call is not evidence" filter never sees
		// it. The grounding itself is kept in the output when the body survives, because provenance
		// belongs with the evidence; it is only barred from VOUCHING for the body.
		if body, ok := agenttools.WebReadResponseBody(summary); ok {
			if agenttools.WebReadOutputFailedAtSource(summary) {
				continue
			}
			if agenttools.ToolOutputLacksReadableContent(body) || agenttools.ToolOutputIsSerializedPayload(body) {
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
		if agenttools.ToolOutputIsSerializedPayload(summary) {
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

// describeWebSourceFailures states which web sources this turn reached and what they returned,
// for a turn whose model produced no answer and whose web reads all failed at the source.
//
// IT RETURNS EMPTY UNLESS EVERY WEB READ FAILED. One source answering 200 means the turn held
// real evidence; that it was not synthesized is a different problem, and claiming "I could not
// retrieve the information" over a successful read would be false. Fail closed to the generic
// notice rather than assert something the record does not support.
func describeWebSourceFailures(session *Session) string {
	msgs := session.Messages()
	seen := map[string]bool{}
	var failures []string
	webReads := 0
	for _, msg := range msgs {
		if msg.Role != "tool" {
			continue
		}
		if _, ok := agenttools.WebReadResponseBody(msg.Content); !ok {
			continue
		}
		webReads++
		f, ok := agenttools.WebReadFailureFromOutput(msg.Content)
		if !ok {
			return "" // a web read that did not fail at the source: say nothing about failure
		}
		host := f.Host
		if host == "" {
			host = "the source"
		}
		line := fmt.Sprintf("%s returned HTTP %s", host, f.Status)
		if seen[line] {
			continue
		}
		seen[line] = true
		failures = append(failures, line)
	}
	if webReads == 0 || len(failures) == 0 {
		return ""
	}
	return "I could not retrieve the information you asked for. " +
		strings.Join(failures, ". ") + ". I have no source data to answer from."
}
