// Package session provides the unified conversation session type shared by
// pipeline and agent layers. It is a leaf package with no internal imports
// beyond core and llm, enabling both layers to use it without circular deps.
package session

import (
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// Session holds the state of an ongoing conversation.
type Session struct {
	ID             string
	AgentID        string
	AgentName      string
	Authority      core.AuthorityLevel
	SecurityClaim  *core.SecurityClaim // Full claim for audit, set by pipeline stage 8.
	Workspace      string
	AllowedPaths   []string
	Channel        string
	ReplyRecipient string
	ScopeKey       string // "platform:chatid", used for cross-channel consent

	messages                []llm.Message
	pendingCalls            []llm.ToolCall
	memoryContext           string            // Pre-retrieved memory block for cognitive scaffold (ARCHITECTURE.md §4).
	recalledOutside         []RecalledOutside // outside-author rows of this turn's memory band (recalled_outside.go)
	memoryIndex             string            // Pre-built memory index block for recall/search tool guidance.
	lessons                 string            // Lesson block of an operator turn (S1); set every turn, empty on other turns.
	configuredAccessSummary string            // Pre-computed authoritative configured-access facts; model-facing grounding for integration-access turns.
	skillGuidance           string            // Matched instruction-skill body; model-facing steering for the turn (never the user-facing answer).
	turnExecutionNote       string            // Transient current-turn scaffold; not persisted or mined as transcript.
	sessionNamesNote        string            // Transient: the user's names for things, rendered after the current turn when it refers back.
	toolRankingFocus        string            // Transient: the resolved action and task that tool ranking embeds instead of the execution note.
	taskIntent              string
	taskComplexity          string
	taskPlannedAction       string
	taskSubgoals            []string
	requiredEvidence        []string

	// Perception artifact (Milestone 2): unified decision record produced
	// after task synthesis. Later stages read these fields instead of
	// re-classifying intent / risk / source-of-truth independently.
	taskSourceOfTruth   string
	taskRequiredTiers   []string
	taskFreshness       bool
	agentRole           string
	turnWeight          string
	turnToolProfile     string
	turnPolicyReason    string
	activeTurnID        string
	turnRequiresTool    float64
	turnTopicShift      float64
	turnLeansInspection bool
	turnLeansLiveWeb      bool
	turnLeansPriorContext bool
	priorLiveWebTurn    string
	sourceArtifacts     []string
	expectedArtifacts   []string
	expectedSourceURLs  []string
	outputContractNote  string
	productKnowledge    string
	priorFindings       []string
	sessionFindingsNote string
	inspectionTarget    string
	inspectionRoots     []string
	destinationTarget   string
	evidenceFloor       EvidenceDegradeFloor // Transient: how far this turn's oldest evidence is degraded (see EvidenceDegradeFloor).

	// priorFailedSources maps a normalized web-source fingerprint (see
	// agenttools.WebSourceFingerprint) to the number of times it permanently
	// failed in earlier turns of this session. The ReAct loop is rebuilt per
	// turn, so its in-turn failure dedup cannot see cross-turn repeats; this
	// DB-rehydrated count (set by the pipeline at turn start) is how the loop
	// recognizes a source that already proved futile. priorFailedSourcesSummary
	// is the operator/model-facing hint listing those sources.
	priorFailedSources        map[string]int
	priorFailedSourcesSummary string
	priorToolWorkSummary      string // ledger of actions already taken, rebuilt from tool_calls on session reload
	// carriedToolNames lists tools this session hydrated (request_tools) or
	// called in earlier turns, most recent first. The per-turn tool policy
	// rebuilds the surface from scratch, so the pruner pins these to keep a
	// tool the conversation already uses on the surface for the follow-up turn.
	carriedToolNames []string
	destinationRoot  string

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
	// the consumer MAY treat as authoritative or MAY fall back: the
	// authoritative behavior is owned by the consumer.
	selectedToolDefs   []llm.ToolDef
	lastAssistantPhase string
	continuation       *ContinuationArtifact
	forceToolCall      bool
	noToolsForTurn     bool
	slowLocalRoute     bool
	contextBudgetCap   int
	assembled          *AssembledContext
	skillsDispatchable bool
	pendingAction      *PendingActionArtifact

	// readOnlyToolSurface confines this turn to read-only tools. Set for
	// autonomous agency actions whose approved action class is read-only
	// (observe/summarize/diagnose); the agent loop blocks any tool that makes
	// execution progress while it is set.
	readOnlyToolSurface bool

	// autonomous marks an agency/cron-executed turn (not a user message); guards
	// that protect a human conversation are relaxed accordingly.
	autonomous bool

	// sharedChat marks a session whose scope holds more than one sender (a group
	// chat). Messages from every member share this session with role "user", so a
	// message with role "user" is not proof that the operator wrote it.
	sharedChat bool

	// v1.0.6 hippocampus table summary for the current turn.
	// Populated by the pipeline's hippocampus stage (see
	// internal/pipeline/pipeline_run_stages.go::stageHippocampusSummary).
	// Consumed by buildAgentContext, which appends the summary as a
	// system message after the memory block so the model has ambient
	// awareness of the database surface (agent-owned tables, knowledge
	// sources, and system table count). Matches Rust's
	// the Rust implementation
	// which calls kopos_db::hippocampus::compact_summary at the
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

	// catalogToolNames holds the tool NAMES of the catalog band (the on-demand
	// surface loadable via request_tools), structurally rather than parsed from
	// the rendered catalog text. Set alongside toolCatalog by the pruning stage.
	// Selected defs + catalog names = the FULL reachable tool surface this turn,
	// which capability-denial grounding uses to reject a denial that falsely
	// claims a PERMANENT capability/authority boundary the agent does not have.
	catalogToolNames []string

	// frozenToolNames holds the tool NAMES of the FROZEN persona surface (KOP-419)
	// when the turn ran the persona path. The context builder reads it to protect
	// those tools from the tool-schema budget evictor: the freeze exists to keep the
	// rendered schemas byte-identical turn to turn, and an evictor that cuts one of
	// them clears the llama.cpp prefix cache the freeze was added to preserve.
	// Memory and the trailing overlay are squeezed instead.
	//
	// Empty means the turn was ranked, not frozen, and the evictor keeps its normal
	// mandatory floor. It holds NAMES, not a bool, so mid-turn request_tools
	// hydration stays evictable: the backstop must still bound what the turn adds.
	frozenToolNames []string

	// lastToolSurfaceDigest holds a digest of the tool surface the pipeline
	// installed on the PREVIOUS turn of this session (KOP-419). It survives the
	// turn, unlike every other field here, because its only purpose is the
	// turn-to-turn comparison: the freeze promises the rendered tool block does
	// not move between turns, and nothing else in the record can confirm or
	// refute that. See Session.SwapToolSurfaceDigest.
	lastToolSurfaceDigest string

	// offSurfaceRealToolBlocked carries, per turn, the NAMES of REAL registered
	// tools the model deliberately called but the embedding-pruned selected
	// surface dropped (blocked tool_not_selected in the agent loop). It is the
	// cross-layer signal that the per-turn selected surface was INSUFFICIENT for a
	// tool the model genuinely wanted, distinct from an unknown/spurious call,
	// which is never recorded here. The pipeline's guard-retry loop reads it to
	// drive the design's Expanded() envelope-widening retry on a light+expandable
	// envelope, so the next attempt runs on the wider surface instead of leaving
	// the model hard-blocked on a starved surface. Unknown tools are excluded so
	// spurious calls keep the plain block + available-tools enumeration.
	offSurfaceRealToolBlocked []string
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

// SetNoToolsForTurn disables tool calling (tool_choice=none) for a pure social
// greeting turn while keeping tool definitions intact for KV-cache prefix stability (KOP-395).
func (s *Session) SetNoToolsForTurn(noTools bool) {
	s.noToolsForTurn = noTools
}

// NoToolsForTurn reports whether tool calling is disabled for the current turn (KOP-395).
func (s *Session) NoToolsForTurn() bool {
	return s.noToolsForTurn
}

// SetSlowLocalRoute records whether this turn resolved to a slow local route. The
// pipeline sets it each turn from the resolved route; the context builder reads it
// (SlowLocalRoute) to cap the history budget on such turns (latency-aware trim, #29).
func (s *Session) SetSlowLocalRoute(slow bool) { s.slowLocalRoute = slow }

// SlowLocalRoute reports whether this turn is on a slow local route.
func (s *Session) SlowLocalRoute() bool { return s.slowLocalRoute }

// SetContextBudgetCap records an explicit per-turn CEILING on the context budget, in tokens
// (0 = uncapped). It travels the same road as SetSlowLocalRoute, which is the other per-turn
// budget ceiling: the pipeline stamps it from the turn's preset and the context builder reads it
// when it resolves the budget.
//
// It exists because a turn's declared tier could not express "this turn must stay small". The
// budget tracks the serving model's window so a big model is not starved by a fixed tier, which is
// right for a conversation and wrong for a scheduled task: a cron run is deterministic and
// self-contained, and giving it a 49k budget because the model can hold one only invites it to
// fill it. A cap is the opposite statement from a tier (a limit rather than a target) so it is a
// separate fact rather than a reinterpretation of BudgetTier, which other readers still use as a
// target.
func (s *Session) SetContextBudgetCap(tokens int) { s.contextBudgetCap = tokens }

// ContextBudgetCap returns this turn's explicit context-budget ceiling in tokens (0 = uncapped).
func (s *Session) ContextBudgetCap() int { return s.contextBudgetCap }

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

// AddSystemMessage appends a system note for this turn. The store does not keep it.
func (s *Session) AddSystemMessage(content string) {
	s.messages = append(s.messages, llm.Message{Role: "system", Content: content, TurnOnly: true})
}

// AddStoredSystemMessage appends a system message loaded from the store.
func (s *Session) AddStoredSystemMessage(content string) {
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

// SetLessons stores the lesson block of the turn. The pipeline sets it on every turn, empty when the
// turn is not the operator's, so a block never outlives the turn it was built for.
func (s *Session) SetLessons(block string) { s.lessons = block }

// Lessons returns the lesson block of the turn, if any.
func (s *Session) Lessons() string { return s.lessons }

// SetConfiguredAccessSummary stores the authoritative configured-access facts
// for the turn. This is model-facing grounding injected into the prompt so the
// model answers integration-access questions truthfully; it is never delivered
// to the user (the leak fix removed the shortcut that emitted it verbatim).
func (s *Session) SetConfiguredAccessSummary(summary string) { s.configuredAccessSummary = summary }

// ConfiguredAccessSummary returns the pre-computed configured-access facts, if any.
func (s *Session) ConfiguredAccessSummary() string { return s.configuredAccessSummary }

// SetSkillGuidance stores the matched instruction-skill body for the turn. This
// is model-facing steering injected into the prompt so the model produces the
// answer informed by the skill; it is never delivered to the user (the design
// north-star: the framework preserves the model's cognition, it does not replace
// a correct answer with the skill's canned text).
func (s *Session) SetSkillGuidance(guidance string) { s.skillGuidance = guidance }

// SkillGuidance returns the matched instruction-skill steering body, if any.
func (s *Session) SkillGuidance() string { return s.skillGuidance }

// SetMemoryIndex stores the pre-built memory index for prompt injection.
func (s *Session) SetMemoryIndex(block string) { s.memoryIndex = block }

// MemoryIndex returns the pre-built memory index block, if any.
func (s *Session) MemoryIndex() string { return s.memoryIndex }

// SetAutonomous marks this turn as agency/cron-executed (not a user message).
func (s *Session) SetAutonomous(v bool) { s.autonomous = v }

// Autonomous reports whether this turn was executed by the agency/cron path.
func (s *Session) Autonomous() bool { return s.autonomous }

// SetHippocampusSummary records the ambient database/table summary
// produced by the pipeline's hippocampus stage. Empty string is valid
// and is the signal "skip injection": consumers must not append an
// empty summary message.
func (s *Session) SetHippocampusSummary(summary string) { s.hippocampusSummary = summary }

// HippocampusSummary returns the ambient database/table summary, or ""
// if the pipeline stage didn't run or produced an empty summary.
func (s *Session) HippocampusSummary() string { return s.hippocampusSummary }

// AddAssistantMessage and related message-history operations moved to
// session_messages.go.

// DowngradeAuthority lowers the session's authority to at most ceiling for the REST of the
// turn, and reports whether it changed anything. It can only ever LOWER: passing a higher
// ceiling is a no-op, so this can never be used to escalate.
//
// The turn's authority is resolved once, from the inbound message, before any tool runs. That
// was sufficient when the only attacker-controlled text arrived with the request -- but the
// agent now reads live web pages mid-turn, so hostile content can enter long after authority
// was fixed. Detecting an injection in tool output and blanking that output left the turn
// running at the authority its benign opening message earned. This is the missing half: a
// mid-turn injection hit costs the turn its privileges, matching the ceiling the pipeline
// would have applied had the same content arrived up front.
func (s *Session) DowngradeAuthority(ceiling core.AuthorityLevel) bool {
	if s.Authority <= ceiling {
		return false
	}
	s.Authority = ceiling
	if s.SecurityClaim != nil {
		s.SecurityClaim.Authority = ceiling
		s.SecurityClaim.ThreatDowngraded = true
	}
	return true
}

// SetSkillsDispatchable records whether skill-first dispatch can run for this turn, so the prompt
// advertises only what this surface can actually do.
//
// Pipeline-owned and carried on the session, the same shape as SetSlowLocalRoute and
// SetSkillGuidance. It exists because the prompt and the pipeline disagreed: the prompt listed
// every skill in the inventory under "## Active Skills" on every surface, while SkillFirstEnabled
// is true for PresetChannel alone, so on the dashboard, API, CLI, TUI, voice, streaming and cron
// surfaces nothing could ever dispatch a skill or inject its body. skill_steering_injected has
// ZERO rows in recorded production history. An agent told it has 32 active skills it cannot apply
// is wrong about itself, which is the one thing it must never be.
func (s *Session) SetSkillsDispatchable(v bool) { s.skillsDispatchable = v }

// SkillsDispatchable reports whether skill-first dispatch can run for this turn.
func (s *Session) SkillsDispatchable() bool { return s.skillsDispatchable }

// MarkEarlierSitting marks the first n messages as history from an earlier sitting. The context
// builder splits only those by topic; the current sitting stays verbatim.
func (s *Session) MarkEarlierSitting(n int) {
	for i := 0; i < n && i < len(s.messages); i++ {
		s.messages[i].EarlierSitting = true
	}
}
