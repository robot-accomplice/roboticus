// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/ledgervocab"
	"kopos/internal/llm"
)

func singleInspectionRoot(session *Session) string {
	if session == nil {
		return ""
	}
	roots := session.InspectionTargetRoots()
	if len(roots) != 1 {
		return ""
	}
	return strings.TrimSpace(roots[0])
}

func (l *Loop) terminateReadOnlyExploration(ctx context.Context, session *Session, tc llm.ToolCall) {
	streak := l.currentReadOnlyExplorationStreak()
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("loop_terminated", "error",
			"terminated exploratory read-only tool churn",
			"The framework stopped repeated read-only exploration because the turn was not making execution progress.",
			map[string]any{
				"reason_code":         "exploratory_tool_churn",
				"tool_name":           tc.Function.Name,
				"tool_call_id":        tc.ID,
				"tool_arguments":      llBoundedSnippet(agenttools.RedactToolInput(tc.Function.Arguments), 800),
				"operation_class":     string(agenttools.OperationClassForName(tc.Function.Name)),
				"exploration_streak":  streak,
				"repeat_threshold":    max(1, l.config.MaxReadOnlyExploration),
				"task_intent":         session.TaskIntent(),
				"task_planned_action": session.TaskPlannedAction(),
			},
		)
		obs.SetSummaryField("primary_diagnosis", "exploratory_tool_churn")
	}
	l.terminate("loop terminated: exploratory read-only tool churn")
	session.AddAssistantMessage(
		"I stopped because this direct execution turn kept gathering context without taking action. The framework treated that as exploratory churn instead of continuing to spend tool calls.",
		nil,
	)
}

func (l *Loop) failedToolCallCount(callKey string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failedCalls[callKey]
}

// priorFailedSourceCount returns how many times this web-read call's normalized
// source already failed permanently in earlier turns of the session. The count
// is DB-rehydrated by the pipeline at turn start (the per-turn loop cannot see
// cross-turn repeats on its own). Returns 0 for non-web tools, calls with no
// resolvable source, or sources with no prior permanent failures.
func priorFailedSourceCount(session *Session, toolName, args string) int {
	if session == nil {
		return 0
	}
	prior := session.PriorFailedSources()
	if len(prior) == 0 {
		return 0
	}
	fingerprint, ok := agenttools.WebSourceFingerprint(toolName, args)
	if !ok {
		return 0
	}
	return prior[fingerprint]
}

func (l *Loop) suppressDuplicateFailedToolCall(ctx context.Context, session *Session, tc llm.ToolCall, failCount int) {
	l.resetReadOnlyExploration()
	output := fmt.Sprintf("[Tool %s suppressed]: This call was already attempted and failed %d times", tc.Function.Name, failCount)
	l.addToolResultAndRecord(ctx, session, tc, tc.Function.Name, tc.Function.Arguments, output, ledgervocab.ToolCallStatusSuppressed, true, 0)
	log.Warn().Str("tool", tc.Function.Name).Int("failures", failCount).Msg("suppressing duplicate failed tool call")
}

func toolAllowedForTurnSurface(session *Session, toolName string) bool {
	if session == nil {
		return true
	}
	selected := session.SelectedToolDefs()
	if selected == nil {
		return true
	}
	normalized := strings.TrimSpace(toolName)
	if normalized == "" {
		return false
	}
	for _, def := range selected {
		if strings.EqualFold(strings.TrimSpace(def.Function.Name), normalized) {
			return true
		}
	}
	return false
}

func selectedToolNamesForTurnSurface(session *Session) []string {
	if session == nil {
		return nil
	}
	selected := session.SelectedToolDefs()
	names := make([]string, 0, len(selected))
	for _, def := range selected {
		if name := strings.TrimSpace(def.Function.Name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// pinToolForPhase makes the named tool available to a shaping phase and reports whether the
// phase may proceed. It is the single place the two branches of the KOP-419 persona freeze
// are decided, because every shaping phase faces the same question: the turn owes an action,
// is there a tool on the surface that can perform it?
//
// FROZEN turn (session.FrozenToolNames() non-empty): never append. The frozen set is the
// operator's persona surface, rendered byte-identical turn to turn so llama.cpp can reuse the
// KV cache. Appending would break that prefix (about 44s of re-prefill on the test host) AND
// override what OS.toml chose to expose. An absent tool on a frozen surface is a configuration
// fact, not a pruning accident, so the caller records the gap and the turn proceeds unshaped.
//
// RANKED turn: append from the registry, exactly as before. Here absence means semantic
// pruning dropped a tool the surface was meant to have, which is the failure the 2026-06-22
// clone soak and the KOP-93 memory RCA both measured.
//
// Returning false when the registry has no such def is a change of behavior and a fix: the
// phases used to return their directive anyway, demanding a tool the model could not see.
func pinToolForPhase(session *Session, req *llm.Request, reg *ToolRegistry, toolName string) bool {
	for _, def := range req.Tools {
		if def.Function.Name == toolName {
			return true
		}
	}
	if len(session.FrozenToolNames()) > 0 || reg == nil {
		return false
	}
	def := reg.DefFor(toolName)
	if def.Function.Name == "" {
		return false
	}
	req.Tools = append(req.Tools, def)
	return true
}

func constrainRequestToolsForArtifactWritePhase(session *Session, req *llm.Request) (string, bool, string) {
	if session == nil || req == nil {
		return "", false, ""
	}
	if len(session.ExpectedArtifactPaths()) == 0 || !sessionRequiresArtifactWriteEvidence(session) {
		return "", false, ""
	}
	sourceURLs := session.ExpectedSourceURLs()
	sourceEvidenceComplete := len(sourceURLs) == 0 || hasSuccessfulWebReadToolMessage(session)
	if !sourceEvidenceComplete || hasSuccessfulArtifactWriteToolMessage(session) {
		return "", false, ""
	}
	writeTools := make([]llm.ToolDef, 0, len(req.Tools))
	for _, def := range req.Tools {
		if agenttools.WritesPersistentArtifact(strings.TrimSpace(def.Function.Name)) {
			writeTools = append(writeTools, def)
		}
	}
	if len(writeTools) == 0 {
		// The turn owes artifact-write evidence and NO tool on the surface can produce it.
		// This phase narrows rather than appends, so there is nothing to fall back on.
		// Report the gap and leave the turn alone: a directive that demands an impossible
		// action is worse than no directive. On a frozen surface the cause is the persona
		// set in OS.toml; on a ranked surface it is the pruner.
		return "", false, string(agenttools.OperationArtifactWrite)
	}
	if len(writeTools) == len(req.Tools) {
		// Already narrow. Nothing to change, and the rendered prefix stays as assembled.
		return "", false, ""
	}
	// Narrowing is KEPT on the frozen path although it breaks the prefix. It is the only
	// forcing mechanism that still works on the local sidecar, which sets
	// RejectRequiredToolChoice and downgrades tool_choice=required to auto. The caller
	// records the break so the re-prefill is attributable in the latency numbers.
	req.Tools = writeTools
	if len(sourceURLs) > 0 {
		return "Source-read evidence has already been collected for this web-sourced artifact turn. The next valid action is a selected artifact-write tool call that produces typed artifact_write proof; final prose alone does not close this turn.", true, ""
	}
	return "This artifact-authoring turn has a known destination path. The next valid action is a selected artifact-write tool call that produces typed artifact_write proof; final prose alone does not close this turn.", true, ""
}

func sessionRequiresArtifactWriteEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, required := range session.RequiredActionEvidence() {
		if strings.TrimSpace(required) == string(agenttools.OperationArtifactWrite) {
			return true
		}
	}
	return false
}

func selectedArtifactWriteToolNamesForTurnSurface(session *Session) string {
	names := selectedToolNamesForTurnSurface(session)
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if agenttools.WritesPersistentArtifact(name) {
			selected = append(selected, name)
		}
	}
	return strings.Join(selected, " or ")
}

func selectedWebReadToolNamesForTurnSurface(session *Session) string {
	names := selectedToolNamesForTurnSurface(session)
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if agenttools.OperationClassForName(name) == agenttools.OperationWebRead {
			selected = append(selected, name)
		}
	}
	return strings.Join(selected, " or ")
}

func shouldBlockArtifactWriteBeforeSourceRead(session *Session, toolName string) bool {
	if session == nil || !agenttools.WritesPersistentArtifact(toolName) {
		return false
	}
	if len(session.ExpectedSourceURLs()) == 0 || len(session.ExpectedArtifactPaths()) == 0 {
		return false
	}
	return !hasSuccessfulWebReadToolMessage(session)
}

func shouldBlockRedundantSourceReadForArtifactWrite(session *Session, toolName string) bool {
	if session == nil || agenttools.OperationClassForName(toolName) != agenttools.OperationWebRead {
		return false
	}
	if len(session.ExpectedSourceURLs()) == 0 || len(session.ExpectedArtifactPaths()) == 0 {
		return false
	}
	if hasSuccessfulArtifactWriteToolMessage(session) {
		return false
	}
	return hasSuccessfulWebReadToolMessage(session)
}

func hasSuccessfulWebReadToolMessage(session *Session) bool {
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if !toolMessageLooksFailed(msg.Content) && strings.TrimSpace(msg.Content) != "" {
			return true
		}
	}
	return false
}

func hasSuccessfulArtifactWriteToolMessage(session *Session) bool {
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || !agenttools.WritesPersistentArtifact(msg.Name) {
			continue
		}
		if !toolMessageLooksFailed(msg.Content) && strings.Contains(msg.Content, `"proof_type":"artifact_write"`) {
			return true
		}
	}
	return false
}

// hasSuccessfulToolMessageNamed reports whether the session contains a non-failed tool
// message for the named tool — used to tell "the agent actually invoked X" apart from
// "the agent narrated X in prose" (a narrated call is assistant content, never a tool role).
func hasSuccessfulToolMessageNamed(session *Session, name string) bool {
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || msg.Name != name {
			continue
		}
		if !toolMessageLooksFailed(msg.Content) && strings.TrimSpace(msg.Content) != "" {
			return true
		}
	}
	return false
}

// constrainRequestToolsForDelegationPhase is pre-response SHAPING (not post-response
// correction) for delegation, a direct mirror of the artifact-write phase. It fires when
// delegation is the required-but-unsatisfied action — either the turn policy requires it,
// or the agent has composed a subagent this session without then orchestrating it (the
// observed narrated-delegation signature: it composed the specialist, then described the
// handoff in prose instead of invoking the tool). It PINS orchestrate-subagents into the
// request so semantic pruning can never drop the one tool that performs the delegation
// (its absence is what makes the model reproduce the call format as text), and returns a
// generation-time directive to invoke it. No prose-rejection pass.
func constrainRequestToolsForDelegationPhase(session *Session, req *llm.Request, reg *ToolRegistry) (string, bool, string) {
	if session == nil || req == nil {
		return "", false, ""
	}
	// Already delegated this session — the action is satisfied, nothing to shape.
	if hasSuccessfulToolMessageNamed(session, "orchestrate-subagents") {
		return "", false, ""
	}
	requiredByPolicy := false
	for _, required := range session.RequiredActionEvidence() {
		if strings.TrimSpace(required) == string(agenttools.OperationDelegation) {
			requiredByPolicy = true
			break
		}
	}
	composedWithoutOrchestrate := hasSuccessfulToolMessageNamed(session, "compose-subagent")
	if !requiredByPolicy && !composedWithoutOrchestrate {
		return "", false, ""
	}
	if !pinToolForPhase(session, req, reg, "orchestrate-subagents") {
		return "", false, string(agenttools.OperationDelegation)
	}
	return "You were asked to delegate to a subagent. The next valid action is an orchestrate-subagents tool call. Describing or narrating the handoff in prose does not perform it. If native tool calling is unavailable, emit only the JSON fallback tool_call block for orchestrate-subagents.", true, ""
}

// constrainRequestToolsForMemoryActionPhase is pre-response SHAPING for a memory-action turn, the
// direct mirror of the artifact-write and delegation phases. It fires when memory_read is the
// required-but-unsatisfied action, PINS recall_memory into the request so semantic pruning cannot
// drop the one tool that performs the read, and returns a generation-time directive to call it.
//
// WHY IT EXISTS (2026-08-07, KOP-93 (#326) baseline-primary RCA). Asked to review its memories, the model
// answered "no proactive action is possible ... 146+ entries exist but contain no actionable
// patterns" with tool_call_count=0 -- it described the contents of memory it never read, fluently
// enough that the constrained router judged the draft adequate and left it alone. recall_memory was
// ON THE SURFACE the whole time (confirmed from the turn's recorded request_tool_schemas_json), so
// availability was never the problem; nothing steered the model to USE it. Making the tool present
// is not the same as shaping the turn to call it.
//
// Shaping here rather than correcting afterwards is the point: the obligation is known BEFORE the
// call, so the read happens on the first inference instead of costing an extra round-trip to detect
// and re-ask -- which on a local model is 150-350s and can put an otherwise-fine turn over its
// liveness budget. Post-response correction is the fallback for when this does not take, not the
// mechanism.
func constrainRequestToolsForMemoryActionPhase(session *Session, req *llm.Request, reg *ToolRegistry) (string, bool, string) {
	if session == nil || req == nil {
		return "", false, ""
	}
	// Already read memory this turn -- the action is satisfied, nothing to shape.
	if hasSuccessfulToolMessageNamed(session, "recall_memory") {
		return "", false, ""
	}
	required := false
	for _, item := range session.RequiredActionEvidence() {
		if strings.TrimSpace(item) == string(agenttools.OperationMemoryRead) {
			required = true
			break
		}
	}
	if !required {
		return "", false, ""
	}
	// recall_memory is in the unconditional mandatory floor, so this pin should always
	// succeed. It is still checked rather than assumed: the floor is enforced in another
	// package, and a gap recorded here is how a broken floor becomes visible instead of
	// turning into a directive for a tool the model cannot see.
	if !pinToolForPhase(session, req, reg, "recall_memory") {
		return "", false, string(agenttools.OperationMemoryRead)
	}
	return "You were asked to work from your memories. The next valid action is a recall_memory tool " +
		"call. Stating what your memory does or does not contain without reading it is not a review of " +
		"it: describe memory only from what a recall_memory result actually returned. If native tool " +
		"calling is unavailable, emit only the JSON fallback tool_call block for recall_memory.", true, ""
}

func toolMessageLooksFailed(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	return strings.HasPrefix(lower, "error:") ||
		strings.Contains(lower, " rejected]:") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "access denied")
}

// Turn-surface scopes. A surface change costs a re-prefill on the inference call that
// renders it, and the two scopes render on DIFFERENT calls: a phase change is paid by the
// call being assembled now, a hydration by the next think pass of the same turn. An A/B
// latency readout that cannot tell them apart attributes the cost to the wrong request.
const (
	turnSurfaceScopeRequest       = "request"
	turnSurfaceScopeNextIteration = "next_iteration"
)

// recordTurnSurfaceMutation is the single place a change to the rendered tool set enters
// the record (Rule 3). Every site that can move the surface reports through it, so a soak
// counts prefix breaks by one event type instead of per-site event names.
//
// On a frozen turn the change clears the llama.cpp KV cache and costs a full re-prefill,
// measured at about 44s for 5.8k tokens on the test host; on a ranked turn there is no
// frozen prefix to lose. Status follows that distinction.
func recordTurnSurfaceMutation(obs llm.InferenceObserver, site, scope string, before, after int, frozen bool) {
	if obs == nil || after == before {
		return
	}
	status := "info"
	if frozen {
		status = "warn"
	}
	detail := "Recorded that a shaping phase changed req.Tools after the request was assembled. The tool set is rendered into the system block, so this changes the prompt prefix. On a turn with a frozen persona surface it clears the llama.cpp KV cache and costs a full re-prefill, which is why the latency of such a turn is not comparable with an unshaped one."
	if scope == turnSurfaceScopeNextIteration {
		detail = "Recorded that the framework hydrated a tool onto the session surface mid-turn. The next think pass of this turn renders the widened set, so that request pays the prefix break, not this one. The widening lasts only until the next user turn, when the pipeline re-derives the persona surface."
	}
	obs.RecordEvent("turn_surface_tools_mutated", status,
		"the offered tool set changed mid-turn",
		detail,
		map[string]any{
			"source":       site,
			"scope":        scope,
			"tools_before": before,
			"tools_after":  after,
			"frozen":       frozen,
		})
}

// hydrateTurnSurface installs a widened tool surface onto the session and records the
// prefix break it causes.
//
// WHY this is a function and not a bare SetSelectedToolDefs (KOP-419). Three sites widen
// the surface mid-turn: request_tools hydration, the yield-resume approval path, and the
// v1.3.10 auto-hydrate on a direct call to a catalog tool. context_request.go prefers the
// session's selected defs over the frozen persona defs, so each of them changes what the
// NEXT think pass renders. The widening is deliberate and bounded — the pipeline's tool
// stage re-derives the frozen surface on the next user turn — but it was unrecorded as a
// surface change, so its re-prefill landed in the latency numbers with nothing to pin it to.
func hydrateTurnSurface(ctx context.Context, session *Session, site string, next []llm.ToolDef) {
	if session == nil {
		return
	}
	before := len(session.SelectedToolDefs())
	session.SetSelectedToolDefs(next)
	recordTurnSurfaceMutation(llm.InferenceObserverFromContext(ctx), site,
		turnSurfaceScopeNextIteration, before, len(next), len(session.FrozenToolNames()) > 0)
}

// recordTurnSurfaceSchemaMutation records a change to a rendered tool's PARAMETER SCHEMA
// (KOP-419). The tool set is unchanged, so recordTurnSurfaceMutation cannot see this: it
// counts tools. The schema renders into the same system block as the names, so a rewrite
// moves the prompt prefix exactly as a membership change does.
//
// The browser ref enum is the one such rewrite today. It is a security mechanism, not an
// optimization: the enum is what stops a decoder forming a fabricated ref, so the break is
// paid on purpose. The record exists so the cost is attributable, not so it can be removed.
func recordTurnSurfaceSchemaMutation(obs llm.InferenceObserver, site string, rewritten, liveRefs int, frozen bool) {
	if obs == nil || rewritten == 0 {
		return
	}
	status := "info"
	if frozen {
		status = "warn"
	}
	obs.RecordEvent("turn_surface_schema_mutated", status,
		"a tool's parameter schema changed mid-turn",
		"Recorded that the framework rewrote the parameter schema of one or more offered tools after the request was assembled. The tool set did not change, so the tool-count check does not see it, but the schema is rendered into the system block: on a turn with a frozen persona surface this clears the llama.cpp KV cache and costs a full re-prefill.",
		map[string]any{
			"source":          site,
			"scope":           turnSurfaceScopeRequest,
			"tools_rewritten": rewritten,
			"live_refs":       liveRefs,
			"frozen":          frozen,
		})
}
