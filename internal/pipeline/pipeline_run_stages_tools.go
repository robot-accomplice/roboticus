// Code organization: part of package pipeline, split from pipeline_run_stages.go (~500-line cap).
package pipeline

import (
	"context"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/artifacts"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turnpolicy"
	"strings"

	"github.com/rs/zerolog/log"
)

// ── Stage 11.6: Tool pruning ───────────────────────────────────────────
//
// Runs after cache-miss and before prepare-inference so early-exit paths
// (delegation, skill-first, shortcut, cache-hit) skip the embedding call
// entirely, while every turn that actually reaches inference has a
// bounded, query-relevant tool set before routing and budget accounting
// observe the request.
//
// Ownership:
//   - Pipeline stage owns the trace contract (`tool_search.*` annotations)
//     and the side effect of writing the selected set onto the session.
//   - The `ToolPruner` adapter owns the actual ranking + budget math
//     (internal/agent/tools::SelectToolDefs).
//
// No-op when the pipeline has no pruner wired (e.g. tests that drive the
// pipeline without the daemon's executor adapter). In that case
// downstream buildAgentContext retains its defensive fallback — see
// internal/daemon/daemon_adapters.go.
//
// is the equivalent owner on the Rust side.

func (p *Pipeline) stageToolPruning(ctx context.Context, pc *pipelineContext) {
	if p.pruner == nil && !pc.policy.LightweightToolSurface {
		return
	}
	pc.tr.BeginStage(trace.StageToolPruning)
	stats, err := applyToolPolicy(ctx, pc.policy, pc.session, p.pruner)
	if err != nil {
		log.Warn().Err(err).Str("session", pc.session.ID).
			Msg("tool pruning failed; buildAgentContext will fall back to defensive pruning")
		pc.tr.Annotate(trace.TraceNSToolSearch+".error", err.Error())
		pc.tr.EndSpan("error")
		return
	}
	trace.AnnotateToolSearchTrace(pc.tr, stats)
	// KOP-419: record the installed surface so a soak can tell whether the frozen
	// prefix actually held across turns, instead of inferring it from the latency
	// the freeze is meant to explain.
	recordToolSurfaceInstalled(ctx, pc.session, "tool_pruning")
	pc.tr.Annotate("turn_weight", string(pc.policy.Weight))
	p.stageToolExecutionNote(pc)
	pc.tr.EndSpan("ok")
}

func (p *Pipeline) stageToolExecutionNote(pc *pipelineContext) {
	if pc == nil || pc.session == nil {
		return
	}
	notes := make([]string, 0, 2)
	if pc.policy.RequireArtifactWrite {
		notes = append(notes, artifactWriteExecutionNote(pc.content, pc.session))
	}
	if pc.policy.ToolProfile == turnpolicy.ToolProfileFocusedWebRead {
		notes = append(notes, focusedWebReadExecutionNote(pc.session))
	}
	if pc.policy.ToolProfile == turnpolicy.ToolProfileFocusedMemoryAction {
		notes = append(notes, focusedMemoryActionExecutionNote(pc.session))
	}
	if pc.policy.RequireCommunication {
		notes = append(notes, communicationExecutionNote(pc.session))
	}
	if pc.policy.SuggestCommunication {
		notes = append(notes, conditionalCommunicationExecutionNote)
	}
	if pc.toolGrounded {
		notes = append(notes, toolGroundingExecutionNote)
	}
	if len(notes) == 0 {
		return
	}
	note := strings.TrimSpace(pc.session.TurnExecutionNote())
	actionNote := strings.Join(notes, "\n")
	if note != "" {
		actionNote = note + "\n" + actionNote
	}
	pc.session.SetTurnExecutionNote(actionNote)
}

// toolGroundingExecutionNote shapes a tool-grounded turn in its first request.
// It is added after tool pruning, so it never changes which tools are ranked.
const toolGroundingExecutionNote = "The answer to this turn depends on current or external state. Check that state with a tool before you answer. If no available tool can check it, say so instead of answering from memory."

func focusedWebReadExecutionNote(session *Session) string {
	if len(selectedToolsByOperation(session, agenttools.OperationWebRead)) > 0 {
		return "This turn requires live public web evidence: prefer direct source/API fetches before generic browser search, treat CAPTCHA/search-shell pages as failures, and ground the answer in observed source values or concrete source failures."
	}
	if session != nil && len(session.SelectedToolDefs()) > 0 {
		return "Public web data is not available because no web-read tool is selected. If the request can be answered with the other available tools on the surface, use them instead of refusing; otherwise state that you cannot verify current external information from the available tool surface."
	}
	return "This turn requires live public web evidence, but no web-read tool is selected. State that you cannot verify current external information from the available tool surface instead of answering from memory or generic knowledge."
}

// communicationExecutionNote shapes a send-imperative turn. Two branches, for the same
// reason focusedWebReadExecutionNote has two: an obligation the turn cannot discharge
// deadlocks it (recorded 2026-08-12), so a turn with no send tool on the surface is told
// to REPORT that blocker, which is itself an acceptable finalization.
func communicationExecutionNote(session *Session) string {
	if len(selectedToolsByOperation(session, agenttools.OperationDataWrite)) > 0 {
		return "This turn instructs you to send a message. Call the selected sending tool and finalize only from its observed result. Never state that a message was sent, or will be sent, without that result: if the send needs approval, say it is waiting for approval; if it failed, report the error."
	}
	return "If this turn instructs you to send a message, no message-sending tool is selected: report that concrete tool-surface blocker and do not state or imply that the message was sent or will be sent. If the user is only sharing context or past events rather than asking you to send a message, answer normally without mentioning missing sending tools."
}

// conditionalCommunicationExecutionNote is the note for a turn where the communication head
// fired but the turn leans social (turnpolicy SuggestCommunication). It sets no obligation: the
// model decides from the user's words. A greeting to the agent is answered as a greeting.
const conditionalCommunicationExecutionNote = "If the user's message asks you to send a message to someone else, send it with a sending tool and report only the observed result; if no sending tool is available, say so. If the message is addressed to you, such as a greeting or thanks, answer it normally: no message needs to be sent."

func focusedMemoryActionExecutionNote(session *Session) string {
	memoryTools := selectedToolsByOperation(session, agenttools.OperationMemoryRead)
	runtimeTools := selectedToolsByOperation(session, agenttools.OperationRuntimeContextRead)
	taskTools := selectedToolsByOperation(session, agenttools.OperationTaskInspection)
	allTools := append(append(memoryTools, runtimeTools...), taskTools...)
	if len(allTools) == 0 {
		return "This memory-backed proactive-action turn requires observed memory or runtime evidence, but no memory/runtime inspection tool is selected. Report that concrete tool-surface blocker instead of listing possible actions."
	}
	return "This memory-backed proactive-action turn requires observed evidence before finalization: call one selected memory, runtime, or task-inspection tool; then report either the concrete useful action found from that evidence, a necessary narrowing question, or that no relevant stored/runtime evidence exists. If native tool calling is unavailable, emit only the JSON fallback tool_call block for the selected tool. Do not narrate intended tool use, invent tool results, claim feedback/memory/policy persistence without persistence-tool evidence, or finalize by listing possible tools or generic proactive ideas."
}

// requiredActionEvidenceForTurn is requiredActionEvidenceForTurnPolicy, except that a turn the
// framework itself classified as CONVERSATIONAL is given no obligation at all.
//
// WHY THE SYNTHESIS OUTRANKS THE PROFILE. The profile is derived from which tools were SELECTED, and
// selection is semantic retrieval: a tool lands on the surface because it scored near the prompt,
// which is not evidence that the user asked for that operation. When the two disagree, the
// classification of what was ASKED is the better witness than what was retrieved.
//
// Recorded (local-sidecar soak 2026-08-12, turn 657cdfe6): "Greet me briefly." retrieved the cron
// tool, which set ToolProfileFocusedScheduling, which obliged the turn to prove scheduling. No
// greeting can discharge that, so reflect refused to finish, the loop churn-terminated on
// same_route_no_progress, and the operator received "I wasn't able to produce an answer" -- the last
// failing turn in that stage. The turn's own synthesis said intent "conversational",
// planned_action "execute_directly", retrieval_needed false, at the moment the obligation was set.
//
// Narrow on purpose. It keys on a POSITIVE "conversational" classification, so an unclassified turn
// keeps its obligation and absent synthesis is not a way to shed one; and a DELEGATING planned
// action overrides the label, because dropping that obligation would re-open the recorded defect
// where an explicit "have a subagent do X" turn never delegated.
func requiredActionEvidenceForTurn(policy turnpolicy.TurnEnvelopePolicy, synthesis tasksynth.TaskSynthesis) []string {
	// A send COMMAND outranks the conversational label, for the same reason a delegating
	// planned action does (see turnIsConversational). The override above exists because a
	// PROFILE is derived from which tools were retrieved, which is not evidence of what was
	// asked. RequireCommunication is derived from the user's own imperative, which is direct
	// evidence of what was asked. Recorded: "email zack the quarterly report" and "reply to
	// that message and copy me" both synthesize as intent "conversational", so without this
	// they would shed a send obligation the user plainly stated. Greetings DID match: on
	// 2026-12-05 "good morning, Duncan!" fired the head (+0.0181 against +0.016), and the
	// agent answered a greeting with a missing-send-tool blocker. A social-leaning turn
	// therefore never reaches this branch: turnpolicy demotes it to SuggestCommunication.
	if policy.RequireCommunication {
		return requiredActionEvidenceForTurnPolicy(policy)
	}
	if turnIsConversational(synthesis) {
		return nil
	}
	return requiredActionEvidenceForTurnPolicy(policy)
}

// turnIsConversational reports a turn the framework classified as social/colloquial rather than as
// a request for an action. Same predicate PrepareForInference uses to enter Conversation Mode, read
// from the synthesis rather than the session so it is available where the obligation is set.
func turnIsConversational(synthesis tasksynth.TaskSynthesis) bool {
	if synthesis.PlannedAction == "delegate_to_specialist" || synthesis.PlannedAction == "compose_subagent" {
		return false
	}
	return synthesis.Intent == "conversational"
}

func requiredActionEvidenceForTurnPolicy(policy turnpolicy.TurnEnvelopePolicy) []string {
	var evidence []string
	if policy.RequireArtifactWrite {
		evidence = append(evidence, string(agenttools.OperationArtifactWrite))
	}
	if policy.ToolProfile == turnpolicy.ToolProfileFocusedWebRead {
		evidence = append(evidence, string(agenttools.OperationWebRead))
	}
	if policy.ToolProfile == turnpolicy.ToolProfileFocusedMemoryAction {
		evidence = append(evidence, string(agenttools.OperationMemoryRead))
	}
	// A delegation-imperative turn requires delegation evidence so the delegation-phase
	// shaping fires: without this the turn retains orchestration tools but the model is
	// never steered to invoke orchestrate-subagents, so it introspects and tries to do the
	// work itself instead of delegating (observed 2026-06-22: an explicit "have a subagent
	// do X" turn never delegated because RequiredActionEvidence was empty here). Keyed on
	// RequireDelegation (a COMMAND to a subagent), not the profile, so a capability/
	// introspection query about subagents — same profile — is not forced to delegate.
	if policy.RequireDelegation {
		evidence = append(evidence, string(agenttools.OperationDelegation))
	}
	// A focused-scheduling turn requires scheduling evidence for the same reason as
	// delegation/artifact-write: the cron tool (low relevance to the task CONTENT) gets
	// pruned off the surface, so the agent is asked to "schedule X" but never receives the
	// cron tool and can only narrate it. The single cron tool serves both list and create,
	// so any cron use satisfies this — no command-vs-query conflation.
	if policy.ToolProfile == turnpolicy.ToolProfileFocusedScheduling {
		evidence = append(evidence, string(agenttools.OperationScheduling))
	}
	// A send-imperative turn requires data-write evidence, so a turn that only
	// ANNOUNCES a send cannot finalize. Recorded (loyd 2026-11-18, Duncan Idaho): the
	// operator said "approved!  send it with me in CC"; the model replied "Sure, I will
	// send the email to zack@example.com with you in CC now." with finish_reason stop
	// and zero tool calls, and no tool_calls, approval_requests or mail_outbox row was
	// written. The agent-side evidence guard could not catch it because this function
	// returned an EMPTY list for that turn: nothing in the policy ever set a data_write
	// obligation.
	//
	// Keyed on RequireCommunication (an explicit send COMMAND), not on a mail tool being
	// on the surface, for the same reason as RequireDelegation: a capability question
	// about mail retrieves the same tools but must not be forced to send.
	//
	// TRADEOFF, stated rather than fixed: OperationDataWrite is coarse. Another
	// data_write tool (move_mail, for example) could in principle discharge a send
	// obligation. Narrowing it would mean a new operation class, and ten non-test sites
	// consume OperationDataWrite, several of them approval and mutation gates. The
	// coarse class still converts a silent non-send into a visible, reflectable failure,
	// which is the defect being fixed.
	if policy.RequireCommunication {
		evidence = append(evidence, string(agenttools.OperationDataWrite))
	}
	return evidence
}

func artifactWriteExecutionNote(prompt string, session *Session) string {
	paths := artifacts.ExpectedArtifactPaths(prompt)
	phrases := artifacts.ExpectedArtifactContentPhrases(prompt)
	urls := artifacts.ExpectedSourceURLs(prompt)
	writeTools := selectedToolsByOperation(session, agenttools.OperationArtifactWrite)
	sourceTools := selectedToolsByOperation(session, agenttools.OperationWebRead)
	var sb strings.Builder
	sb.WriteString("This turn requires artifact-write proof: call the selected artifact-writing tool and finalize only from its typed artifact_write proof. If the write cannot be performed, report the concrete tool, policy, sandbox, provider, or filesystem blocker.")
	if len(writeTools) > 0 {
		sb.WriteString(" Artifact-writing tool(s): ")
		sb.WriteString(strings.Join(writeTools, " or "))
		sb.WriteString(".")
	}
	if len(urls) > 0 {
		sb.WriteString(" This is a source-read then artifact-write sequence: first call the selected source-read tool")
		if len(sourceTools) > 0 {
			sb.WriteString(" (")
			sb.WriteString(strings.Join(sourceTools, " or "))
			sb.WriteString(")")
		}
		sb.WriteString(" with URL(s): ")
		sb.WriteString(strings.Join(urls, " or "))
		sb.WriteString("; after a successful source-read, the next action must be the artifact-writing tool, not another source read and not final prose; failed source-read attempts are not source evidence.")
	}
	if len(paths) > 0 {
		sb.WriteString(" Required destination path(s): ")
		sb.WriteString(strings.Join(paths, " or "))
		sb.WriteString(".")
	}
	if len(phrases) > 0 {
		sb.WriteString(" Required content phrase(s): ")
		sb.WriteString(strings.Join(phrases, "; "))
		sb.WriteString(".")
	}
	return sb.String()
}

func selectedToolsByOperation(session *Session, class agenttools.OperationClass) []string {
	if session == nil {
		return nil
	}
	seen := map[string]struct{}{}
	var names []string
	for _, def := range session.SelectedToolDefs() {
		name := strings.TrimSpace(def.Function.Name)
		if name == "" || agenttools.OperationClassForName(name) != class {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		names = append(names, name)
	}
	return names
}
