// Code organization: part of package session, split from session.go (~500-line cap).
package session

import "strings"

// SetTurnExecutionNote stores execution-only current-turn context. This is
// for framework-derived scaffolding such as short-followup expansion: it may
// reach the model as a system note, but it must not become durable transcript
// text, UI chat history, or memory-mining input.
func (s *Session) SetTurnExecutionNote(note string) {
	s.turnExecutionNote = note
}

// TurnExecutionNote returns execution-only current-turn context, if present.
func (s *Session) TurnExecutionNote() string { return s.turnExecutionNote }

// SetToolRankingFocus stores the text that tool ranking embeds for this turn,
// or "" to clear it. A resumed pending action sets it to the action and the
// original task only, so the execution note's instruction boilerplate does not
// dilute the ranking query.
func (s *Session) SetToolRankingFocus(focus string) { s.toolRankingFocus = focus }

// ToolRankingFocus returns the tool-ranking text set for this turn, if any.
func (s *Session) ToolRankingFocus() string { return s.toolRankingFocus }

// SetSessionNamesNote stores the names the user gave things in this session, rendered for this turn,
// or "" to clear it. Kept apart from the execution note on purpose: conversation mode and tool pruning
// read the execution note, and this note must not change either.
func (s *Session) SetSessionNamesNote(note string) { s.sessionNamesNote = note }

// SessionNamesNote returns the note set for this turn, if any.
func (s *Session) SessionNamesNote() string { return s.sessionNamesNote }

// SetTaskVerificationHints stores pipeline-computed task state so later stages
// can verify responses against structured intent/subgoals instead of re-deriving
// everything from raw prompt text.
func (s *Session) SetTaskVerificationHints(intent, complexity, plannedAction string, subgoals []string) {
	s.taskIntent = intent
	s.taskComplexity = complexity
	s.taskPlannedAction = plannedAction
	s.taskSubgoals = append([]string(nil), subgoals...)
}

// TaskIntent returns the pipeline-computed intent label, if any.
func (s *Session) TaskIntent() string { return s.taskIntent }

// TaskComplexity returns the pipeline-computed complexity label, if any.
func (s *Session) TaskComplexity() string { return s.taskComplexity }

// TaskPlannedAction returns the pipeline-computed planned action, if any.
func (s *Session) TaskPlannedAction() string { return s.taskPlannedAction }

// TaskSubgoals returns verifier-oriented subgoals computed by the pipeline.
func (s *Session) TaskSubgoals() []string { return append([]string(nil), s.taskSubgoals...) }

// SetRequiredActionEvidence stores pipeline-owned proof obligations for the
// current turn. Values are semantic operation class names such as
// "artifact_write"; downstream loops must not finalize claimed completion
// until matching proof exists or a concrete blocker is observed.
func (s *Session) SetRequiredActionEvidence(evidence []string) {
	seen := make(map[string]struct{}, len(evidence))
	s.requiredEvidence = s.requiredEvidence[:0]
	for _, item := range evidence {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		s.requiredEvidence = append(s.requiredEvidence, trimmed)
	}
}

// RequiredActionEvidence returns the current turn's proof obligations.
func (s *Session) RequiredActionEvidence() []string {
	return append([]string(nil), s.requiredEvidence...)
}

// SetPerception stores the pipeline-computed perception artifact so later
// stages can consume source-of-truth, required tiers, and freshness
// without re-classifying.
func (s *Session) SetPerception(sourceOfTruth string, requiredTiers []string, freshness bool) {
	s.taskSourceOfTruth = sourceOfTruth
	s.taskRequiredTiers = append([]string(nil), requiredTiers...)
	s.taskFreshness = freshness
}

// TaskSourceOfTruth returns the perception source-of-truth label.
func (s *Session) TaskSourceOfTruth() string { return s.taskSourceOfTruth }

// TaskRequiredTiers returns the memory tiers retrieval must consult.
func (s *Session) TaskRequiredTiers() []string {
	return append([]string(nil), s.taskRequiredTiers...)
}

// TaskFreshness returns whether the answer depends on current state.
func (s *Session) TaskFreshness() bool { return s.taskFreshness }

// SetAgentRole records whether this session is operating as the operator-facing
// orchestrator or as a bounded subagent worker.
func (s *Session) SetAgentRole(role string) { s.agentRole = role }

// AgentRole returns the role assigned to the active session.
func (s *Session) AgentRole() string { return s.agentRole }

// SetTurnEnvelopePolicy records the pipeline-selected turn weight, focused tool
// profile, and reason so downstream request assembly and routing consume the
// same classification.
func (s *Session) SetTurnEnvelopePolicy(weight, toolProfile, reason string) {
	s.turnWeight = weight
	s.turnToolProfile = toolProfile
	s.turnPolicyReason = reason
}

// SetTurnClassificationMargins records the embedding turn-classifier margins
// computed once at decomposition so later turn consumers (policy content
// derivation, guard context assembly) reuse the same classification instead of
// re-embedding. Stored as primitives because the TurnClassification type lives
// in the pipeline package (which imports this one).
func (s *Session) SetTurnClassificationMargins(requiresTool, topicShift float64) {
	s.turnRequiresTool = requiresTool
	s.turnTopicShift = topicShift
}

// TurnClassificationMargins returns the per-turn classifier margins recorded by
// SetTurnClassificationMargins (zero values when no classifier ran).
func (s *Session) TurnClassificationMargins() (requiresTool, topicShift float64) {
	return s.turnRequiresTool, s.turnTopicShift
}

// SetTurnLeansInspection records the inspection head's decision for the turn
// (TurnClassification.LeansInspection) so the guards judge the same turn the
// router judged. False when no classifier ran: abstain never forces inspection.
func (s *Session) SetTurnLeansInspection(lean bool) { s.turnLeansInspection = lean }

// TurnLeansInspection returns the value recorded by SetTurnLeansInspection.
func (s *Session) TurnLeansInspection() bool { return s.turnLeansInspection }

// SetTurnLeansLiveWeb records the live-web head decision for the turn so the guards judge the
// same turn the router judged. False when no classifier ran: abstain never forces a web read.
func (s *Session) SetTurnLeansLiveWeb(lean bool) { s.turnLeansLiveWeb = lean }

// TurnLeansLiveWeb returns the value recorded by SetTurnLeansLiveWeb.
func (s *Session) TurnLeansLiveWeb() bool { return s.turnLeansLiveWeb }

// SetPriorLiveWebTurn records the earlier user turn whose live-web obligation this turn
// inherits, or "" when it inherits none. The pipeline resolves it once per turn at
// decomposition and sets it unconditionally, so a value never carries over from the previous
// turn. Consumers append it when non-empty and do not repeat the inheritance gate.
func (s *Session) SetPriorLiveWebTurn(turn string) { s.priorLiveWebTurn = turn }

// PriorLiveWebTurn returns the value recorded by SetPriorLiveWebTurn.
func (s *Session) PriorLiveWebTurn() string { return s.priorLiveWebTurn }

// TurnWeight returns the pipeline-selected turn weight for the active turn.
func (s *Session) TurnWeight() string { return s.turnWeight }

// TurnToolProfile returns the pipeline-selected tool profile for the active
// turn.
func (s *Session) TurnToolProfile() string { return s.turnToolProfile }

// TurnPolicyReason returns the rationale for the current turn weight.
func (s *Session) TurnPolicyReason() string { return s.turnPolicyReason }

// SetSourceArtifacts records prompt-declared source artifacts that the current
// turn is expected to read from rather than mutate.
func (s *Session) SetSourceArtifacts(paths []string) {
	s.sourceArtifacts = append([]string(nil), paths...)
}

// SourceArtifacts returns the prompt-declared source artifacts for the current
// turn. Callers must treat the result as immutable.
func (s *Session) SourceArtifacts() []string { return append([]string(nil), s.sourceArtifacts...) }

// SetExpectedArtifactPaths records current-turn operator-specified artifact
// destinations. Tool-call normalization consumes this as a narrow repair
// boundary for model-added leading slashes; it does not grant new path
// authority.
func (s *Session) SetExpectedArtifactPaths(paths []string) {
	seen := make(map[string]struct{}, len(paths))
	s.expectedArtifacts = s.expectedArtifacts[:0]
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		s.expectedArtifacts = append(s.expectedArtifacts, trimmed)
	}
}

// ExpectedArtifactPaths returns current-turn operator-specified artifact
// destinations.
func (s *Session) ExpectedArtifactPaths() []string {
	return append([]string(nil), s.expectedArtifacts...)
}

// SetOutputContractNote records the current turn's output contracts, restated for the model, or ""
// when the turn has none. The pipeline sets it every turn; the context builder renders it as the
// last message of the request.
func (s *Session) SetOutputContractNote(note string) {
	s.outputContractNote = strings.TrimSpace(note)
}

// OutputContractNote returns the current turn's output-contract note, or "".
func (s *Session) OutputContractNote() string { return s.outputContractNote }

// SetExpectedSourceURLs records operator-specified source URLs for the current
// turn. These are used only to ground source-read tool arguments; they do not
// grant network authority outside the selected tool surface.
func (s *Session) SetExpectedSourceURLs(urls []string) {
	seen := make(map[string]struct{}, len(urls))
	s.expectedSourceURLs = s.expectedSourceURLs[:0]
	for _, url := range urls {
		trimmed := strings.TrimSpace(url)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		s.expectedSourceURLs = append(s.expectedSourceURLs, trimmed)
	}
}

// ExpectedSourceURLs returns a defensive copy of current-turn source URLs.
func (s *Session) ExpectedSourceURLs() []string {
	return append([]string(nil), s.expectedSourceURLs...)
}

// SetPriorFailedSources records the cross-turn permanent-failure counts for web
// sources, keyed by normalized fingerprint. The session stores a defensive copy.
func (s *Session) SetPriorFailedSources(counts map[string]int) {
	if len(counts) == 0 {
		s.priorFailedSources = nil
		return
	}
	copied := make(map[string]int, len(counts))
	for k, v := range counts {
		copied[k] = v
	}
	s.priorFailedSources = copied
}

// PriorFailedSources returns a defensive copy of the cross-turn permanent-failure
// counts for web sources. Returns nil when none were recorded for this turn.
func (s *Session) PriorFailedSources() map[string]int {
	if len(s.priorFailedSources) == 0 {
		return nil
	}
	out := make(map[string]int, len(s.priorFailedSources))
	for k, v := range s.priorFailedSources {
		out[k] = v
	}
	return out
}

// SetCarriedToolNames records the tools carried over from earlier turns of
// this session. The session stores a defensive copy.
func (s *Session) SetCarriedToolNames(names []string) {
	if len(names) == 0 {
		s.carriedToolNames = nil
		return
	}
	s.carriedToolNames = append([]string(nil), names...)
}

// CarriedToolNames returns a defensive copy of the tools carried over from
// earlier turns of this session, most recent first.
func (s *Session) CarriedToolNames() []string {
	return append([]string(nil), s.carriedToolNames...)
}

// SetPriorFailedSourcesSummary records the model-facing hint that lists web
// sources which already failed permanently in earlier turns.
func (s *Session) SetPriorFailedSourcesSummary(summary string) { s.priorFailedSourcesSummary = summary }

// PriorFailedSourcesSummary returns the model-facing previously-failed-sources
// hint for the current turn, if any.
func (s *Session) PriorFailedSourcesSummary() string { return s.priorFailedSourcesSummary }

// SetPriorToolWorkSummary records the model-facing ledger of actions the agent has already taken
// in this session, rebuilt from the durable tool_calls record. Only user/assistant/system messages
// are persisted, so without this a restored session has no idea what it already did and redoes it.
func (s *Session) SetPriorToolWorkSummary(summary string) { s.priorToolWorkSummary = summary }

// PriorToolWorkSummary returns the already-done ledger for this turn ("" when there is none).
func (s *Session) PriorToolWorkSummary() string { return s.priorToolWorkSummary }

// SetInspectionTargetSummary records the authoritative inspection-target hint
// for the current turn. Empty string means no focused inspection target could
// be resolved.
func (s *Session) SetInspectionTargetSummary(summary string) { s.inspectionTarget = summary }

// InspectionTargetSummary returns the authoritative inspection-target hint for
// the current turn, if any.
func (s *Session) InspectionTargetSummary() string { return s.inspectionTarget }

// SetInspectionTargetRoots records resolved filesystem roots for the current
// inspection turn. These are execution anchors, not transcript content.
func (s *Session) SetInspectionTargetRoots(paths []string) {
	s.inspectionRoots = append([]string(nil), paths...)
}

// InspectionTargetRoots returns resolved filesystem roots for the current
// inspection turn. Callers must treat the result as immutable.
func (s *Session) InspectionTargetRoots() []string {
	return append([]string(nil), s.inspectionRoots...)
}

// SetDestinationTargetSummary records the authoritative destination hint for
// the current turn's filesystem authoring, if any.
func (s *Session) SetDestinationTargetSummary(summary string) { s.destinationTarget = summary }

// DestinationTargetSummary returns the authoritative destination hint for the
// current turn's filesystem authoring, if any.
func (s *Session) DestinationTargetSummary() string { return s.destinationTarget }

// SetDestinationTargetRoot records the resolved writable root for the current
// turn's filesystem authoring, if any. This is execution state, not transcript
// prose.
func (s *Session) SetDestinationTargetRoot(root string) { s.destinationRoot = root }

// DestinationTargetRoot returns the resolved writable root for the current
// turn's filesystem authoring, if any.
func (s *Session) DestinationTargetRoot() string { return s.destinationRoot }

// MarkAnswerFrameworkAuthored records that THIS turn's answer was written by the framework -- an
// honest-limitation notice or a synthesis -- rather than produced by the model.
//
// WHY IT IS A FLAG AND NOT A PHRASE. The framework's notices are written into the same content field
// a model answer occupies, and nothing distinguished them, so a gate could score "I wasn't able to
// produce an answer" as a model answer: 4 of 9 turns in the 2026-08-12 local-chat-host soak, every
// one counted as a passing local turn. The only other way to recover the fact is to match the prose,
// which is the reconstruction this project bans -- and which had already rotted, since the matcher
// in internal/llm greps for wording production no longer emits.
//
// Per-turn, like the rest of this file: it describes the answer being finalized, not the session.
func (s *Session) MarkAnswerFrameworkAuthored() { s.answerFrameworkAuthored = true }

// AnswerFrameworkAuthored reports whether the framework, not the model, wrote this turn's answer.
// Consumers use it to refuse to GRADE the turn as model output; it is not a failure signal, and a
// turn can be marked and still be the right thing to have said.
func (s *Session) AnswerFrameworkAuthored() bool { return s.answerFrameworkAuthored }

// SetProductKnowledgeGrounding records the source-backed documentation passage granted to the
// current turn, or "" when none was. The pipeline sets it every turn, so a passage never carries
// over; the prompt renders it in the dynamic grounding, in front of the user turn.
func (s *Session) SetProductKnowledgeGrounding(text string) {
	s.productKnowledge = strings.TrimSpace(text)
}

// ProductKnowledgeGrounding returns the current turn's documentation passage, or "".
func (s *Session) ProductKnowledgeGrounding() string { return s.productKnowledge }

// SetPriorFindings records what this session's earlier read-only enumerations found, one rendered
// line each (workledger.Findings). The pipeline turns them into a trailing note on a turn that
// refers back.
func (s *Session) SetPriorFindings(lines []string) { s.priorFindings = append([]string(nil), lines...) }

// PriorFindings returns the recorded findings lines.
func (s *Session) PriorFindings() []string { return append([]string(nil), s.priorFindings...) }

// SetSessionFindingsNote records the trailing findings note for the current turn, or "".
func (s *Session) SetSessionFindingsNote(note string) {
	s.sessionFindingsNote = strings.TrimSpace(note)
}

// SessionFindingsNote returns the current turn's findings note, or "".
func (s *Session) SessionFindingsNote() string { return s.sessionFindingsNote }

// SetSharedChat marks a session whose scope holds more than one sender (a group chat).
// See sharedChat.
func (s *Session) SetSharedChat(v bool) { s.sharedChat = v }

// SharedChat reports whether this session's scope holds more than one sender.
func (s *Session) SharedChat() bool { return s.sharedChat }

// EvidenceDegradeFloor records, for one turn, how many of the turn's oldest evidence chunks the
// context builder ships degraded: the first Stubbed chunks lose their tool-result payload, and the
// first Elided of those are dropped and declared. Turn identifies the turn it belongs to; a floor
// for another turn does not apply.
//
// It exists so that each call of a turn degrades the same chunks as the call before it. A local
// inference server reuses its prompt cache only up to the first changed message, so a degradation
// that moves by one chunk per call re-reads the whole turn on every call.
type EvidenceDegradeFloor struct {
	Turn    string
	Stubbed int
	Elided  int
}

// EvidenceDegradeFloor returns the degradation floor recorded for the current turn.
func (s *Session) EvidenceDegradeFloor() EvidenceDegradeFloor { return s.evidenceFloor }

// SetEvidenceDegradeFloor records the degradation floor for the current turn.
func (s *Session) SetEvidenceDegradeFloor(f EvidenceDegradeFloor) { s.evidenceFloor = f }
