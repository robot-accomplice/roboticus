// Package session provides the unified conversation session type shared by
// pipeline and agent layers. It is a leaf package with no internal imports
// beyond core and llm, enabling both layers to use it without circular deps.
package session

import (
	"encoding/json"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// Session holds the state of an ongoing conversation.
type Session struct {
	ID             string
	AgentID        string
	AgentName      string
	Authority      core.AuthorityLevel
	SecurityClaim  *core.SecurityClaim // Full claim for audit — set by pipeline stage 8.
	Workspace      string
	AllowedPaths   []string
	Channel        string
	ReplyRecipient string
	ScopeKey       string // "platform:chatid" — used for cross-channel consent

	messages                []llm.Message
	pendingCalls            []llm.ToolCall
	memoryContext           string // Pre-retrieved memory block for cognitive scaffold (ARCHITECTURE.md §4).
	memoryIndex             string // Pre-built memory index block for recall/search tool guidance.
	configuredAccessSummary string // Pre-computed authoritative configured-access facts; model-facing grounding for integration-access turns.
	turnExecutionNote       string // Transient current-turn scaffold; not persisted or mined as transcript.
	taskIntent              string
	taskComplexity          string
	taskPlannedAction       string
	taskSubgoals            []string
	requiredEvidence        []string

	// Perception artifact (Milestone 2): unified decision record produced
	// after task synthesis. Later stages read these fields instead of
	// re-classifying intent / risk / source-of-truth independently.
	taskRisk           string
	taskSourceOfTruth  string
	taskRequiredTiers  []string
	taskFreshness      bool
	agentRole          string
	turnWeight         string
	turnToolProfile    string
	turnPolicyReason   string
	turnRequiresTool   float64
	turnTopicShift     float64
	sourceArtifacts    []string
	expectedArtifacts  []string
	expectedSourceURLs []string
	inspectionTarget   string
	inspectionRoots    []string
	destinationTarget  string

	// priorFailedSources maps a normalized web-source fingerprint (see
	// agenttools.WebSourceFingerprint) to the number of times it permanently
	// failed in earlier turns of this session. The ReAct loop is rebuilt per
	// turn, so its in-turn failure dedup cannot see cross-turn repeats; this
	// DB-rehydrated count (set by the pipeline at turn start) is how the loop
	// recognizes a source that already proved futile. priorFailedSourcesSummary
	// is the operator/model-facing hint listing those sources.
	priorFailedSources        map[string]int
	priorFailedSourcesSummary string
	destinationRoot           string

	// v1.0.6 typed evidence artifact (see verification_evidence.go).
	// Populated by the pipeline after retrieval; consumed by the
	// verifier instead of re-parsing the rendered memoryContext text.
	verificationEvidence *VerificationEvidence
	// verificationEvidenceDerived tracks whether the current artifact
	// was synthesized from rendered memory text for compatibility
	// callers rather than supplied explicitly by the pipeline.
	verificationEvidenceDerived bool

	// v1.0.6 selected tool set for the current turn.
	// Populated by the pipeline's tool-pruning stage (query-time
	// semantic ranking + budget enforcement; see
	// internal/pipeline/pipeline_run_stages.go::stageToolPruning and
	// internal/agent/tools/tool_search.go). Consumed by the
	// agent-context builder so the ContextBuilder attaches exactly the
	// tools the pipeline selected instead of bulk-injecting everything
	// at loop time.
	//
	// nil means "no pipeline stage ran" (typical for non-pipeline
	// callers such as isolated executor-adapter tests). An empty
	// non-nil slice means "pipeline ran but produced no tools," which
	// the consumer MAY treat as authoritative or MAY fall back — the
	// authoritative behavior is owned by the consumer.
	selectedToolDefs   []llm.ToolDef
	lastAssistantPhase string
	continuation       *ContinuationArtifact
	forceToolCall      bool
	pendingAction      *PendingActionArtifact

	// readOnlyToolSurface confines this turn to read-only tools. Set for
	// autonomous agency actions whose approved action class is read-only
	// (observe/summarize/diagnose); the agent loop blocks any tool that makes
	// execution progress while it is set.
	readOnlyToolSurface bool

	// autonomous marks an agency/cron-executed turn (not a user message); guards
	// that protect a human conversation are relaxed accordingly.
	autonomous bool

	// v1.0.6 hippocampus table summary for the current turn.
	// Populated by the pipeline's hippocampus stage (see
	// internal/pipeline/pipeline_run_stages.go::stageHippocampusSummary).
	// Consumed by buildAgentContext, which appends the summary as a
	// system message after the memory block so the model has ambient
	// awareness of the database surface (agent-owned tables, knowledge
	// sources, and system table count). Matches Rust's
	// crates/roboticus-pipeline/src/core/context_builder.rs:356-369
	// which calls roboticus_db::hippocampus::compact_summary at the
	// same position.
	//
	// Empty string means either (a) the pipeline stage didn't run, or
	// (b) the registry is empty. Consumers MUST NOT inject an empty
	// hippocampus message.
	hippocampusSummary string

	// v1.1.0 tool catalog string for the current turn.
	// Populated by the pipeline's tool-pruning stage (via PruneTools) or the
	// adapter's fallback path. Carries the thin catalog band (name+description
	// rows) that buildAgentContext injects via ContextBuilder.SetToolCatalog so
	// the model can call request_tools to hydrate catalog tools into the live
	// surface. Empty when no catalog was produced (all tools fit in the native
	// head) or when the pipeline stage did not run.
	toolCatalog string
}

// New creates a session with the given identity.
func New(id, agentID, agentName string) *Session {
	return &Session{
		ID:        id,
		AgentID:   agentID,
		AgentName: agentName,
		Authority: core.AuthorityExternal,
	}
}

// Messages returns the full message history.
func (s *Session) Messages() []llm.Message { return s.messages }

// ContinuationArtifact returns the one-shot provider-agnostic continuation
// payload prepared by the reflective R, if any.
func (s *Session) ContinuationArtifact() *ContinuationArtifact { return s.continuation }

// SetContinuationArtifact stores the one-shot continuation payload that the
// next think request should consume instead of raw session replay.
func (s *Session) SetContinuationArtifact(artifact *ContinuationArtifact) {
	s.continuation = artifact
}

// ConsumeContinuationArtifact returns the prepared continuation payload and
// clears it from the session.
func (s *Session) ConsumeContinuationArtifact() *ContinuationArtifact {
	artifact := s.continuation
	s.continuation = nil
	return artifact
}

// SetForceToolCall arms a one-shot signal that the NEXT inference for this turn
// must use tool_choice=required. It is set when a guard retry detects the model
// narrated an action instead of calling a tool (task_deferral / execution_truth):
// re-prompting in text is ignored by weaker/non-thinking models on tool_choice=auto,
// so we force the call. One-shot so it only forces the retry's opening inference,
// not the post-tool-result step (which must be free to produce the final answer).
func (s *Session) SetForceToolCall(force bool) {
	s.forceToolCall = force
}

// ConsumeForceToolCall reports whether the next inference must force a tool call,
// clearing the flag so it applies to a single inference only.
func (s *Session) ConsumeForceToolCall() bool {
	force := s.forceToolCall
	s.forceToolCall = false
	return force
}

// PendingActionArtifact returns typed assistant-proposed continuation state
// for short operator confirmations such as "please do" or "continue".
func (s *Session) PendingActionArtifact() *PendingActionArtifact {
	if s.pendingAction != nil {
		artifact := *s.pendingAction
		return &artifact
	}
	if artifact := DetectPendingActionArtifact(s.LastAssistantContent()); artifact != nil {
		return artifact
	}
	return nil
}

// SetMessages replaces the full message history.
// The caller owns the replacement slice and should treat it as immutable after
// handing it to the session.
func (s *Session) SetMessages(messages []llm.Message) {
	s.messages = messages
}

// DiscardLatestAssistantMessageWithoutToolCalls removes an unsupported final
// assistant prose message from live retry context while preserving observed
// tool messages and tool-call correlation history. Guard-rejected final prose
// must not become fresh prompt evidence for action-evidence retries.
func (s *Session) DiscardLatestAssistantMessageWithoutToolCalls() bool {
	if len(s.messages) == 0 {
		return false
	}
	last := s.messages[len(s.messages)-1]
	if last.Role != "assistant" || len(last.ToolCalls) > 0 {
		return false
	}
	s.messages = s.messages[:len(s.messages)-1]
	s.lastAssistantPhase = ""
	s.pendingAction = nil
	return true
}

// AddUserMessage appends a user message.
func (s *Session) AddUserMessage(content string) {
	s.AddUserMessageWithTopic(content, "")
}

// AddUserMessageWithTopic appends a user message with its persisted topic tag.
func (s *Session) AddUserMessageWithTopic(content, topicTag string) {
	s.AddUserMessageWithParts(content, nil, topicTag)
}

// AddUserMessageWithParts appends a user message with canonical multimodal
// parts. The text projection stays in Content for compatibility; ContentParts
// preserve the typed media contract for provider dispatch and future memory
// intake.
func (s *Session) AddUserMessageWithParts(content string, parts []llm.ContentPart, topicTag string) {
	msg := llm.Message{Role: "user", Content: content, TopicTag: topicTag}
	if len(parts) > 0 {
		msg.ContentParts = append([]llm.ContentPart(nil), parts...)
	}
	s.messages = append(s.messages, msg)
}

// AddSystemMessage appends a system message.
func (s *Session) AddSystemMessage(content string) {
	s.messages = append(s.messages, llm.Message{Role: "system", Content: content})
}

// SetMemoryContext stores pre-retrieved memory for cognitive scaffold injection.
// Called by the pipeline before delegation/skill-first so early-exit paths
// still have full cognitive context (ARCHITECTURE.md §4).
func (s *Session) SetMemoryContext(block string) {
	s.memoryContext = block
	// Compatibility bridge: callers that only set the rendered memory
	// block still get a typed verification artifact at the session
	// boundary. Downstream stages consume typed data only.
	if s.verificationEvidence == nil || s.verificationEvidenceDerived {
		s.verificationEvidence = deriveVerificationEvidenceFromMemoryContext(block)
		s.verificationEvidenceDerived = true
	}
}

// MemoryContext returns the pre-retrieved memory block, if any.
func (s *Session) MemoryContext() string { return s.memoryContext }

// SetConfiguredAccessSummary stores the authoritative configured-access facts
// for the turn. This is model-facing grounding injected into the prompt so the
// model answers integration-access questions truthfully; it is never delivered
// to the user (the leak fix removed the shortcut that emitted it verbatim).
func (s *Session) SetConfiguredAccessSummary(summary string) { s.configuredAccessSummary = summary }

// ConfiguredAccessSummary returns the pre-computed configured-access facts, if any.
func (s *Session) ConfiguredAccessSummary() string { return s.configuredAccessSummary }

// SetMemoryIndex stores the pre-built memory index for prompt injection.
func (s *Session) SetMemoryIndex(block string) { s.memoryIndex = block }

// MemoryIndex returns the pre-built memory index block, if any.
func (s *Session) MemoryIndex() string { return s.memoryIndex }

// SetToolCatalog stores the rendered tool catalog for prompt injection.
// Called by the pipeline's PruneTools path (or the adapter fallback) after
// SelectToolDefsWithCatalog produces the catalog band; consumed by
// buildAgentContext to feed ContextBuilder.SetToolCatalog.
func (s *Session) SetToolCatalog(c string) { s.toolCatalog = c }

// ToolCatalog returns the pipeline-computed tool catalog, if any.
func (s *Session) ToolCatalog() string { return s.toolCatalog }

// SetTurnExecutionNote stores execution-only current-turn context. This is
// for framework-derived scaffolding such as short-followup expansion: it may
// reach the model as a system note, but it must not become durable transcript
// text, UI chat history, or memory-mining input.
func (s *Session) SetTurnExecutionNote(note string) {
	s.turnExecutionNote = note
}

// TurnExecutionNote returns execution-only current-turn context, if present.
func (s *Session) TurnExecutionNote() string { return s.turnExecutionNote }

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
// stages can consume risk, source-of-truth, required tiers, and freshness
// without re-classifying.
func (s *Session) SetPerception(risk, sourceOfTruth string, requiredTiers []string, freshness bool) {
	s.taskRisk = risk
	s.taskSourceOfTruth = sourceOfTruth
	s.taskRequiredTiers = append([]string(nil), requiredTiers...)
	s.taskFreshness = freshness
}

// TaskRisk returns the perception risk label (low / medium / high).
func (s *Session) TaskRisk() string { return s.taskRisk }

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

// SetPriorFailedSourcesSummary records the model-facing hint that lists web
// sources which already failed permanently in earlier turns.
func (s *Session) SetPriorFailedSourcesSummary(summary string) { s.priorFailedSourcesSummary = summary }

// PriorFailedSourcesSummary returns the model-facing previously-failed-sources
// hint for the current turn, if any.
func (s *Session) PriorFailedSourcesSummary() string { return s.priorFailedSourcesSummary }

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

// SetSelectedToolDefs records the tool set the pipeline selected for this
// turn (after query-time semantic ranking + token-budget enforcement).
// Callers should always pass a newly-allocated slice so later mutations
// don't leak through shared backing arrays; this setter stores the
// reference as-is and does not copy.
func (s *Session) SetSelectedToolDefs(defs []llm.ToolDef) { s.selectedToolDefs = defs }

// SelectedToolDefs returns the pipeline-selected tool set for this turn,
// or nil if no pruning stage ran. Returns the underlying slice by
// reference — callers must not mutate. Consumers that need to append
// should copy first.
func (s *Session) SelectedToolDefs() []llm.ToolDef { return s.selectedToolDefs }

// SetReadOnlyToolSurface confines this turn to read-only tools (set for
// read-only agency action classes). See readOnlyToolSurface.
func (s *Session) SetReadOnlyToolSurface(v bool) { s.readOnlyToolSurface = v }

// ReadOnlyToolSurface reports whether this turn is confined to read-only tools.
func (s *Session) ReadOnlyToolSurface() bool { return s.readOnlyToolSurface }

// SetAutonomous marks this turn as agency/cron-executed (not a user message).
func (s *Session) SetAutonomous(v bool) { s.autonomous = v }

// Autonomous reports whether this turn was executed by the agency/cron path.
func (s *Session) Autonomous() bool { return s.autonomous }

// SetHippocampusSummary records the ambient database/table summary
// produced by the pipeline's hippocampus stage. Empty string is valid
// and is the signal "skip injection" — consumers must not append an
// empty summary message.
func (s *Session) SetHippocampusSummary(summary string) { s.hippocampusSummary = summary }

// HippocampusSummary returns the ambient database/table summary, or ""
// if the pipeline stage didn't run or produced an empty summary.
func (s *Session) HippocampusSummary() string { return s.hippocampusSummary }

// AddAssistantMessage appends an assistant message with optional tool calls.
func (s *Session) AddAssistantMessage(content string, toolCalls []llm.ToolCall) {
	s.AddAssistantMessageWithPhase(content, toolCalls, "")
}

// AddAssistantMessageWithReasoning appends an assistant message with
// provider-facing reasoning side-channel state. The reasoning content is used
// only for providers that require same-turn thinking-mode tool-call continuity;
// it is not user-facing answer prose.
func (s *Session) AddAssistantMessageWithReasoning(content, reasoningContent string, toolCalls []llm.ToolCall, phase string) {
	s.addAssistantMessage(content, reasoningContent, toolCalls, phase, "")
}

// AddAssistantMessageWithTopic appends an assistant message with a persisted topic tag.
func (s *Session) AddAssistantMessageWithTopic(content string, toolCalls []llm.ToolCall, topicTag string) {
	s.addAssistantMessage(content, "", toolCalls, "", topicTag)
}

// AddAssistantMessageWithPhase appends an assistant message and records which
// execution phase produced it when the caller knows that provenance.
func (s *Session) AddAssistantMessageWithPhase(content string, toolCalls []llm.ToolCall, phase string) {
	s.addAssistantMessage(content, "", toolCalls, phase, "")
}

func (s *Session) addAssistantMessage(content, reasoningContent string, toolCalls []llm.ToolCall, phase, topicTag string) {
	historyToolCalls := append([]llm.ToolCall(nil), toolCalls...)
	pendingToolCalls := append([]llm.ToolCall(nil), toolCalls...)
	s.messages = append(s.messages, llm.Message{
		Role: "assistant", Content: content, ReasoningContent: reasoningContent, ToolCalls: historyToolCalls, TopicTag: topicTag,
	})
	s.pendingCalls = pendingToolCalls
	s.lastAssistantPhase = phase
	s.pendingAction = DetectPendingActionArtifact(content)
}

// AddToolResult appends a tool result message.
func (s *Session) AddToolResult(callID, toolName, output string, isError bool) {
	s.AddToolResultWithMetadata(callID, toolName, output, nil, isError)
}

// AddToolResultWithMetadata appends a tool result message with optional typed
// metadata preserved for later verification/RCA consumers.
func (s *Session) AddToolResultWithMetadata(callID, toolName, output string, metadata json.RawMessage, isError bool) {
	content := output
	if isError {
		content = "Error: " + output
	}
	s.messages = append(s.messages, llm.Message{
		Role: "tool", Content: content, ToolCallID: callID, Name: toolName, Metadata: metadata,
	})
	remaining := s.pendingCalls[:0]
	for _, tc := range s.pendingCalls {
		if tc.ID != callID {
			remaining = append(remaining, tc)
		}
	}
	s.pendingCalls = remaining
}

// PendingToolCalls returns tool calls not yet resolved.
func (s *Session) PendingToolCalls() []llm.ToolCall {
	return append([]llm.ToolCall(nil), s.pendingCalls...)
}

// LastAssistantContent returns the most recent assistant message content.
func (s *Session) LastAssistantContent() string {
	for i := len(s.messages) - 1; i >= 0; i-- {
		if s.messages[i].Role == "assistant" {
			return s.messages[i].Content
		}
	}
	return ""
}

// LastAssistantPhase returns the execution phase that produced the most recent
// assistant message when known. Empty string means the provenance was not
// recorded by the caller.
func (s *Session) LastAssistantPhase() string { return s.lastAssistantPhase }

// TurnCount returns the number of user messages (conversation turns).
func (s *Session) TurnCount() int {
	count := 0
	for _, m := range s.messages {
		if m.Role == "user" {
			count++
		}
	}
	return count
}

// MessageCount returns total messages in history.
func (s *Session) MessageCount() int { return len(s.messages) }
