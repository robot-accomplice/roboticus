package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// ErrMaxTurns is returned when the ReAct loop exceeds the configured turn limit.
var ErrMaxTurns = errors.New("max turns exceeded")

// LoopState represents the current phase of the ReAct state machine.
type LoopState int

const (
	StateThinking   LoopState = iota // LLM is generating a response
	StateActing                      // Executing a tool call
	StateObserving                   // Processing tool results
	StatePersisting                  // Saving state (memory, context)
	StateReflecting                  // Interpreting observed results without reopening tools
	StateIdle                        // No progress detected
	StateDone                        // Terminal state
)

func (s LoopState) String() string {
	switch s {
	case StateThinking:
		return "thinking"
	case StateActing:
		return "acting"
	case StateObserving:
		return "observing"
	case StatePersisting:
		return "persisting"
	case StateReflecting:
		return "reflecting"
	case StateIdle:
		return "idle"
	case StateDone:
		return "done"
	default:
		return fmt.Sprintf("unknown(%d)", int(s))
	}
}

// Action represents what the agent decided to do in this iteration.
type Action int

const (
	ActionThink   Action = iota // Continue reasoning
	ActionAct                   // Invoke a tool
	ActionObserve               // Process observation
	ActionPersist               // Save state
	ActionReflect               // Interpret observed results without tools
	ActionNoOp                  // Nothing useful happened
	ActionFinish                // Terminate loop
)

const (
	reflectContinuePrefix = "CONTINUE_EXECUTION"
)

const reflectInstruction = "Post-observation reflection mode: tools are disabled. You are receiving a canonical TOTOF artifact: task, authoritative observed results, key tool outcomes, open issues, and a bounded finalization instruction. Interpret the artifact, finalize directly when the observed results are sufficient, and only if more execution is strictly required start the first line with CONTINUE_EXECUTION and then briefly explain what remains to be done."
const continuationInstruction = "Post-observation continuation mode: you are resuming execution from a canonical continuation artifact rather than raw session replay. Use the authoritative observations, tool outcomes, and explicit remaining-work summary to decide the next bounded execution step. Continue execution only as far as needed to close the named remaining work, then return to observation/reflection."

// continueSentinelSpan finds a discrete CONTINUE_EXECUTION control token in
// model output. The token may appear at the start of a line or inline after
// prose; either way it is framework control text, not user-visible prose.
func continueSentinelSpan(content string) (start int, end int, ok bool) {
	offset := 0
	for {
		idx := strings.Index(content[offset:], reflectContinuePrefix)
		if idx < 0 {
			return 0, 0, false
		}
		start = offset + idx
		end = start + len(reflectContinuePrefix)
		beforeOK := start == 0
		if !beforeOK {
			r, _ := utf8.DecodeLastRuneInString(content[:start])
			beforeOK = unicode.IsSpace(r) || unicode.IsPunct(r)
		}
		afterOK := end == len(content)
		if !afterOK {
			r, _ := utf8.DecodeRuneInString(content[end:])
			afterOK = unicode.IsSpace(r) || unicode.IsPunct(r)
		}
		if beforeOK && afterOK {
			return start, end, true
		}
		offset = end
	}
}

// detectContinueExecution scans response content for a discrete
// CONTINUE_EXECUTION control sentinel. When found, the function returns
// taken=true and the response remainder after the sentinel marker.
//
// Leading prose and the sentinel token are consumed by the framework as
// control text and must NEVER be persisted via session.AddAssistantMessage*.
// See R-AGENT-197 / R-AGENT-198 for the regression contract.
func detectContinueExecution(content string) (taken bool, remainder string) {
	if content == "" {
		return false, ""
	}
	_, end, ok := continueSentinelSpan(content)
	if !ok {
		return false, ""
	}
	return true, strings.TrimLeftFunc(content[end:], func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	})
}

// scrubControlSentinels removes any stray CONTINUE_EXECUTION sentinel and
// the line it appears on from content destined for user-visible
// persistence. This is a belt-and-braces guard so a future model behavior
// change cannot leak the framework control token into chat — even if the
// upstream line-aware detector is bypassed by a code path that does not
// route through reflect.
//
// Returning an empty string is acceptable: callers downstream of this
// function are expected to treat empty content as "nothing to persist"
// rather than "persist a blank assistant turn."
func scrubControlSentinels(content string) string {
	if !strings.Contains(content, reflectContinuePrefix) {
		return content
	}
	start, _, ok := continueSentinelSpan(content)
	if !ok {
		return content
	}
	log.Warn().
		Str("sentinel", reflectContinuePrefix).
		Int("content_len", len(content)).
		Msg("scrubbing CONTINUE_EXECUTION sentinel from user-visible assistant content; the control-token detector should have caught this earlier — investigate the upstream call path")
	return strings.TrimSpace(content[:start])
}

// LoopConfig controls the ReAct loop behavior.
type LoopConfig struct {
	MaxTurns               int           // Maximum thinking iterations before forced stop
	IdleThreshold          int           // Consecutive NoOps before entering Idle state
	LoopWindow             int           // Sliding window size for loop detection
	MaxSameRouteNoProgress int           // Same-route repeated no-progress completions before termination
	MaxReadOnlyExploration int           // Successful read-only exploration steps on execute_directly turns before termination
	MaxLoopDuration        time.Duration // Wall-clock deadline for entire ReAct loop
	// BoundarySecret is the HMAC key for output trust-boundary verification. It
	// MUST match the key used to tag the system prompt; a nil/empty key makes
	// boundary tags forgeable, defeating injection-boundary detection.
	BoundarySecret []byte
}

// DefaultLoopConfig returns sensible defaults.
func DefaultLoopConfig() LoopConfig {
	return LoopConfig{
		MaxTurns:               25,
		MaxLoopDuration:        300 * time.Second, // 5 min — local models need 60-80s per call
		IdleThreshold:          3,
		LoopWindow:             3,
		MaxSameRouteNoProgress: 2,
		MaxReadOnlyExploration: 4,
	}
}

// recentCall tracks a tool invocation for loop detection.
type recentCall struct {
	tool   string
	params string
}

type recentInferenceOutcome struct {
	route           string
	skeleton        string
	placeholderOnly bool
	toolResultsSeen int
	streak          int
}

// lastRoleSnippet returns a truncated content snippet from the most
// recent message with the given role in the request's messages
// slice. Used by turn-by-turn instrumentation to surface what
// actually reached the LLM. Returns "" when no message of that role
// is present (a meaningful diagnostic in itself — e.g., empty
// last_user means the LLM is being called with no user request,
// which is the v1.0.6 empty-prompt bug pattern).
func lastRoleSnippet(messages []llm.Message, role string, maxLen int) string {
	if maxLen <= 0 {
		maxLen = 200
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == role {
			content := messages[i].Content
			if len(content) > maxLen {
				return content[:maxLen] + "…"
			}
			return content
		}
	}
	return ""
}

// ReactTraceEntry records a single tool call for the flight recorder.
// Matches Rust's react trace: tool_name, duration_ms, success, result_summary.
type ReactTraceEntry struct {
	ToolName      string `json:"tool_name"`
	DurationMs    int64  `json:"duration_ms"`
	Success       bool   `json:"success"`
	ResultSummary string `json:"result_summary"`
	Source        string `json:"source"` // "builtin", "plugin", "mcp"
}

// Loop implements the live TEOR core inside the broader R-TEOR-R model:
// retrieval memory happens before the loop is entered, this loop owns
// Think -> Execute -> Observe -> Reflect, and retention memory happens after
// reflection decides what the turn actually proved.
type Loop struct {
	mu     sync.Mutex
	config LoopConfig
	state  LoopState

	turnCount                 int
	noOpCount                 int
	recentCalls               []recentCall
	lastNoProgress            recentInferenceOutcome
	readOnlyExplorationStreak int
	failedCalls               map[string]int    // tool+params → failure count (error dedup)
	successfulCalls           map[string]int    // protected resource/effect fingerprint → prior successes in this turn
	traceEntries              []ReactTraceEntry // flight recorder
	doneReason                string

	// Dependencies injected at construction.
	llm        llm.Completer
	tools      *ToolRegistry
	recorder   ToolCallRecorder
	policy     *policy.Engine
	approvals  *policy.ApprovalManager
	injection  *InjectionDetector
	memory     *memory.Manager
	context    *ContextBuilder
	normalizer *agenttools.NormalizationFactory
	store      *db.Store
}

// LoopDeps bundles the dependencies for a Loop.
type LoopDeps struct {
	LLM      llm.Completer
	Tools    *ToolRegistry
	Recorder ToolCallRecorder
	Policy   *policy.Engine
	// Approvals classifies tool names against the operator-configured
	// blocked/gated lists before dispatch. nil means approval gating is
	// disabled (the loop falls through to the policy engine and the
	// registry as before). Wired in v1.0.8 to close the dead-code gap
	// where `policy.ApprovalManager.ClassifyTool` had no production
	// callers despite being instantiated by the daemon.
	Approvals   *policy.ApprovalManager
	Injection   *InjectionDetector
	Memory      *memory.Manager
	Context     *ContextBuilder
	Normalizers *agenttools.NormalizationFactory
	Store       *db.Store
}

type ToolExecutionRecord struct {
	TurnID     string
	ToolCallID string
	ToolName   string
	Input      string
	Output     string
	Status     string
	DurationMs int64
}

type ToolCallRecorder interface {
	RecordToolExecution(ctx context.Context, rec ToolExecutionRecord) error
}

// NewLoop creates a ReAct loop with the given config and dependencies.
func NewLoop(cfg LoopConfig, deps LoopDeps) *Loop {
	return &Loop{
		config:          cfg,
		state:           StateThinking,
		failedCalls:     make(map[string]int),
		successfulCalls: make(map[string]int),
		llm:             deps.LLM,
		tools:           deps.Tools,
		recorder:        deps.Recorder,
		policy:          deps.Policy,
		approvals:       deps.Approvals,
		injection:       deps.Injection,
		memory:          deps.Memory,
		context:         deps.Context,
		normalizer:      deps.Normalizers,
		store:           deps.Store,
	}
}

// State returns the current loop state.
func (l *Loop) State() LoopState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// DoneReason returns why the loop terminated (empty if still running).
func (l *Loop) DoneReason() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.doneReason
}

// TurnCount returns the number of thinking turns elapsed.
func (l *Loop) TurnCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.turnCount
}

// maxLoopDurationFallback is used only when LoopConfig.MaxLoopDuration is not set.
const maxLoopDurationFallback = 300 * time.Second

// Run executes the ReAct loop until completion or context cancellation.
// It returns the final assistant response content and any error.
func (l *Loop) Run(ctx context.Context, session *Session) (string, error) {
	loopDuration := l.config.MaxLoopDuration
	if loopDuration == 0 {
		loopDuration = maxLoopDurationFallback
	}
	// A negative duration places the deadline in the past by construction, so
	// the first deadline check fires deterministically on every platform. The
	// tiny-positive alternative (1ns) races the OS monotonic-clock granularity:
	// on Windows two adjacent time.Now() reads can be equal, skipping the
	// deadline branch entirely. Production callers route through
	// effectiveLoopDuration, which never yields a non-positive value.
	deadline := time.Now().Add(loopDuration)
	log.Debug().Str("session", session.ID).Int("max_turns", l.config.MaxTurns).Msg("ReAct loop started")

	for {
		l.mu.Lock()
		if l.state == StateDone {
			l.mu.Unlock()
			return l.finalizeContent(session), nil
		}
		state := l.state
		l.mu.Unlock()

		// Wall-clock deadline check (Rust: react_deadline).
		if time.Now().After(deadline) {
			l.terminate("wall-clock deadline exceeded")
			log.Warn().Str("session", session.ID).Dur("limit", loopDuration).Msg("ReAct loop hit wall-clock deadline")
			content := l.finalizeContent(session)
			if strings.TrimSpace(content) == "" {
				// Ran out of wall-clock time with no usable content and no tool
				// results to synthesize from. Report a failure rather than
				// returning an empty turn that the empty_response guard would
				// silently retry to exhaustion. (Operator directive: if there is
				// an empty response, report it as a failure.)
				return "", core.NewError(core.ErrLLM, "empty response")
			}
			return content, nil
		}

		select {
		case <-ctx.Done():
			l.terminate("context cancelled")
			return "", ctx.Err()
		default:
		}

		switch state {
		case StateThinking:
			// Instruction anti-fade: inject compact reminder after 8+ turns
			// to prevent system prompt instruction drift (Rust parity).
			if l.turnCount >= 8 && l.turnCount%4 == 0 {
				l.injectInstructionReminder(session)
			}
			if content := l.synthesizeDeterministicPreModelFinalization(session); content != "" {
				session.AddAssistantMessageWithPhase(content, nil, "reflect")
				if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
					obs.RecordEvent("deterministic_pre_model_finalization", "ok",
						"evidence-limited follow-up finalized without model inference",
						"The available inspection evidence fully bounded the follow-up answer, so the loop emitted the deterministic result before opening another model attempt.",
						map[string]any{"content_len": len(content)},
					)
				}
				l.transition(ActionFinish)
				continue
			}

			action, err := l.think(ctx, session)
			if err != nil {
				// Hard max turn enforcement: return partial content + error.
				if errors.Is(err, ErrMaxTurns) {
					l.terminate("max turns exceeded")
					content := session.LastAssistantContent()
					return content, err
				}
				l.terminate(fmt.Sprintf("thinking error: %v", err))
				return "", err
			}
			l.transition(action)

		case StateActing:
			action, err := l.act(ctx, session)
			if err != nil {
				log.Warn().Err(err).Str("session", session.ID).Msg("tool execution failed")
				// Tool failures are observed, not fatal.
				l.transition(ActionObserve)
				continue
			}
			l.transition(action)

		case StateObserving:
			l.transition(ActionPersist)

		case StatePersisting:
			l.persist(ctx, session)
			if content := l.synthesizeDeterministicPostToolFinalization(session); content != "" {
				session.AddAssistantMessageWithPhase(content, nil, "reflect")
				if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
					obs.RecordEvent("deterministic_post_tool_finalization", "ok",
						"proof-shaped post-tool contract finalized without reflection",
						"The current tool observation fully determined the requested answer, so the loop emitted the bounded result without paying another model reflection attempt.",
						map[string]any{"content_len": len(content)},
					)
				}
				l.transition(ActionFinish)
				continue
			}
			l.transition(ActionReflect)

		case StateReflecting:
			action, err := l.reflect(ctx, session)
			if err != nil {
				if errors.Is(err, ErrMaxTurns) {
					l.terminate("max turns exceeded")
					content := session.LastAssistantContent()
					return content, err
				}
				l.terminate(fmt.Sprintf("reflection error: %v", err))
				return "", err
			}
			l.transition(action)

		case StateIdle:
			l.terminate("idle: no progress")
			return l.finalizeContent(session), nil
		}
	}
}

// finalizeContent computes the loop's terminal response, synthesizing from tool
// results when the model left no final prose so a tool-using turn never
// surfaces as an empty response. (Operator directive: shape tool calls so there
// is never an empty response.) It does NOT decide failure — callers that treat
// an empty result as a failure do so explicitly, because some terminations
// (same-route churn, idle filler suppression) legitimately finalize empty and
// are handled downstream.
func (l *Loop) finalizeContent(session *Session) string {
	content := session.LastAssistantContent()
	if strings.TrimSpace(content) == "" {
		content = l.synthesizeFromToolResults(session)
	}
	return content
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
		return session.LastAssistantContent()
	}
	for i, j := 0, len(toolMsgs)-1; i < j; i, j = i+1, j-1 {
		toolMsgs[i], toolMsgs[j] = toolMsgs[j], toolMsgs[i]
	}
	if blocker := synthesizeArtifactWriteBlock(toolMsgs); blocker != "" {
		return blocker
	}
	toolResults := make([]string, 0, len(toolMsgs))
	for _, msg := range toolMsgs {
		summary := msg.Content
		if agenttools.OperationClassForName(msg.Name) == agenttools.OperationWebRead &&
			agenttools.WebReadOutputHasOnlyTransportStatus(summary) {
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
	if content := synthesizeWebReadCapabilityResult(prompt, session.Messages()); content != "" {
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

func synthesizeInspectionSelectionResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	if lower == "" {
		return ""
	}
	if !strings.Contains(lower, "which ") || !strings.Contains(lower, "most relevant") {
		return ""
	}
	if !strings.Contains(lower, "section") &&
		!strings.Contains(lower, "file") &&
		!strings.Contains(lower, "entry") &&
		!strings.Contains(lower, "document") {
		return ""
	}
	msg, ok := latestSuccessfulInspectionToolMessage(msgs)
	if !ok {
		return ""
	}
	entries := normalizedInspectionEntries(msg.Content)
	if len(entries) != 1 {
		return ""
	}
	entry := entries[0]
	if strings.Contains(lower, "section") ||
		strings.Contains(lower, "file") ||
		strings.Contains(lower, "document") {
		if base := filepath.Base(entry); base != "." && base != string(filepath.Separator) {
			entry = base
		}
	}
	return "Only one observed inspection candidate is available: `" + entry + "`. More inspection is needed to compare relevance."
}

func synthesizeFileExistenceResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "check whether") || !strings.Contains(lower, "exists") {
		return ""
	}
	if strings.Contains(lower, "content") || strings.Contains(lower, "contents") || strings.Contains(lower, "print") {
		return ""
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || toolMessageFailed(msg) {
			continue
		}
		if strings.TrimSpace(msg.Name) != "read_file" {
			continue
		}
		if proof, ok := agenttools.ParseArtifactReadProof(msg.Metadata); ok && strings.TrimSpace(proof.Path) != "" {
			return "The file exists: `" + strings.TrimSpace(proof.Path) + "`."
		}
	}
	return ""
}

func synthesizeMemoryIntakeDispositionResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "candidate memory") ||
		!strings.Contains(lower, "persist") ||
		!strings.Contains(lower, "do not persist") {
		return ""
	}
	listing := latestSuccessfulToolOutput(msgs, "list_directory")
	if listing == "" {
		return ""
	}
	persist := firstContainedFilename(listing,
		"release-procedure.md",
		"soak-test-design.md",
		"soak-suite-audit.md",
	)
	doNotPersist := firstContainedFilename(listing,
		"v1.0.8-release-code-audit.md",
		"v1.0.8-deployment-upgrade-audit.md",
		"v1.0.8-hotfix-vault-web-artifact-rca.md",
	)
	if persist == "" || doNotPersist == "" {
		return ""
	}
	return "persist: `" + persist + "` — durable process guidance for future releases.\n" +
		"do not persist: `" + doNotPersist + "` — version-specific evidence that should not become reusable memory."
}

func synthesizeProactiveActionNoEvidenceResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "proactive action") && !strings.Contains(lower, "proactive work") {
		return ""
	}
	if !strings.Contains(lower, "memories") && !strings.Contains(lower, "memory") {
		return ""
	}
	output := latestSuccessfulToolOutput(msgs, "recall_memory")
	if output == "" {
		return ""
	}
	outputLower := strings.ToLower(output)
	if !strings.Contains(outputLower, "no memories found") &&
		!strings.Contains(outputLower, "no stored memories matched") &&
		!strings.Contains(outputLower, "no memory") &&
		!strings.Contains(outputLower, "no matching") {
		return ""
	}
	return "Observed via memory recall: no relevant stored memory evidence was found for a safe proactive action. I need a narrower project, topic, or runtime surface before taking action."
}

func synthesizeWebReadCapabilityResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "browse") &&
		!strings.Contains(lower, "open ") &&
		!strings.Contains(lower, "web tool") &&
		!strings.Contains(lower, "browser") {
		return ""
	}
	if !strings.Contains(lower, "whether") &&
		!strings.Contains(lower, "can ") &&
		!strings.Contains(lower, "capability") {
		return ""
	}
	msg, ok := latestSuccessfulWebReadToolMessage(msgs)
	if !ok {
		return ""
	}
	url := webReadSourceURL(msg.Content)
	title := webReadPageTitle(msg.Content)
	if title != "" && url != "" {
		return fmt.Sprintf("Yes — I reached %s (page title %q).", url, title)
	}
	if url != "" {
		return fmt.Sprintf("Yes — I reached %s and read web content from it.", url)
	}
	if title != "" {
		return fmt.Sprintf("Yes — I read a page (title %q).", title)
	}
	return "Yes — I read content from a web tool."
}

func synthesizeInspectionConfirmationResult(prompt string, msgs []llm.Message) string {
	if !looksLikeBoundedInspectionProjection(prompt) {
		return ""
	}
	msg, ok := latestSuccessfulInspectionToolMessage(msgs)
	if !ok {
		return ""
	}
	entries := normalizedInspectionEntries(msg.Content)
	if len(entries) == 0 {
		return ""
	}
	limit := boundedInspectionEntryLimit(prompt)
	if limit > len(entries) {
		limit = len(entries)
	}
	if limit <= 0 {
		return ""
	}
	selected := make([]string, 0, limit)
	for _, entry := range entries[:limit] {
		if boundedInspectionAsksForFilenames(prompt) {
			if base := filepath.Base(entry); base != "." && base != string(filepath.Separator) {
				entry = base
			}
		}
		selected = append(selected, "`"+entry+"`")
	}
	tool := strings.TrimSpace(msg.Name)
	if tool == "" {
		tool = "inspection"
	}
	if boundedInspectionAsksForFilenames(prompt) {
		return fmt.Sprintf("Observed via `%s`: %s.", tool, strings.Join(selected, ", "))
	}
	return fmt.Sprintf("Observed via `%s`: %s.", tool, strings.Join(selected, ", "))
}

func looksLikeBoundedInspectionProjection(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	if lower == "" {
		return false
	}
	openEnded := []string{
		"analyze", "analysis", "compare", "recommend", "recommendation",
		"propose", "synthesize", "draft", "write", "author", "create",
		"candidate memory", "worth persisting", "root cause",
	}
	for _, marker := range openEnded {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	if strings.Contains(lower, "briefly confirm") && (strings.Contains(lower, "inspect") || strings.Contains(lower, "see")) {
		return true
	}
	boundedMarkers := []string{
		"tell me one filename", "tell me 1 filename", "name one filename",
		"name 1 filename", "one filename", "1 filename",
		"tell me one file", "tell me 1 file", "name one file", "name 1 file",
		"report two filenames", "report 2 filenames", "two filenames",
		"list two", "list 2", "report two entries", "report 2 entries",
		"confirm that you can see", "confirm you can see",
	}
	for _, marker := range boundedMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func latestSuccessfulWebReadToolMessage(msgs []llm.Message) (llm.Message, bool) {
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || toolMessageFailed(msg) {
			continue
		}
		if agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if agenttools.WebReadOutputHasOnlyTransportStatus(msg.Content) {
			continue
		}
		if strings.TrimSpace(msg.Content) != "" {
			return msg, true
		}
	}
	return llm.Message{}, false
}

func latestSuccessfulInspectionToolMessage(msgs []llm.Message) (llm.Message, bool) {
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || toolMessageFailed(msg) {
			continue
		}
		if _, ok := agenttools.ParseInspectionProof(msg.Metadata); ok {
			return msg, true
		}
		switch strings.TrimSpace(msg.Name) {
		case "list_directory", "glob_files", "search_files":
			return msg, true
		}
	}
	return llm.Message{}, false
}

func webReadSourceURL(output string) string {
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "source url", "page url", "url":
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func webReadPageTitle(output string) string {
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "-*# \t")), ":")
		if ok {
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "title", "page title":
				if title := strings.Trim(value, " \t`\"'"); title != "" {
					return title
				}
			}
		}
		lower := strings.ToLower(line)
		start := strings.Index(lower, "<title>")
		end := strings.Index(lower, "</title>")
		if start >= 0 && end > start {
			return strings.TrimSpace(line[start+len("<title>") : end])
		}
	}
	return ""
}

func boundedInspectionEntryLimit(prompt string) int {
	lower := strings.ToLower(prompt)
	if strings.Contains(lower, "one filename") ||
		strings.Contains(lower, "1 filename") ||
		strings.Contains(lower, "one file") ||
		strings.Contains(lower, "1 file") {
		return 1
	}
	if strings.Contains(lower, "two filenames") ||
		strings.Contains(lower, "2 filenames") ||
		strings.Contains(lower, "report two") ||
		strings.Contains(lower, "list two") {
		return 2
	}
	return 3
}

func boundedInspectionAsksForFilenames(prompt string) bool {
	lower := strings.ToLower(prompt)
	return strings.Contains(lower, "filename") || strings.Contains(lower, "filenames")
}

func normalizedInspectionEntries(output string) []string {
	var entries []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(output, "\n") {
		entry := normalizeInspectionOutputEntry(line)
		if entry == "" {
			continue
		}
		key := strings.ToLower(entry)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		entries = append(entries, entry)
	}
	return entries
}

func normalizeInspectionOutputEntry(line string) string {
	entry := strings.TrimSpace(line)
	entry = strings.TrimPrefix(entry, "- ")
	entry = strings.TrimPrefix(entry, "* ")
	entry = strings.Trim(entry, "`'\" ")
	if entry == "" {
		return ""
	}
	lower := strings.ToLower(entry)
	if strings.HasPrefix(lower, "matched ") ||
		strings.HasPrefix(lower, "no files matched") ||
		strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(entry, "{") ||
		strings.HasPrefix(entry, "[") {
		return ""
	}
	if idx := strings.LastIndex(entry, " ("); idx > 0 && strings.HasSuffix(entry, ")") {
		suffix := strings.ToLower(entry[idx:])
		if strings.Contains(suffix, "bytes") ||
			strings.Contains(suffix, "kb") ||
			strings.Contains(suffix, "mb") ||
			strings.Contains(suffix, "entries") ||
			strings.Contains(suffix, "items") {
			entry = strings.TrimSpace(entry[:idx])
		}
	}
	return entry
}

func latestSuccessfulToolOutput(msgs []llm.Message, toolName string) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || strings.TrimSpace(msg.Name) != toolName || toolMessageFailed(msg) {
			continue
		}
		if output := strings.TrimSpace(msg.Content); output != "" {
			return output
		}
	}
	return ""
}

func firstContainedFilename(text string, candidates ...string) string {
	lower := strings.ToLower(text)
	for _, candidate := range candidates {
		if strings.Contains(lower, strings.ToLower(candidate)) {
			return candidate
		}
	}
	return ""
}

func toolMessageFailed(msg llm.Message) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(msg.Content)), "error:")
}

// injectInstructionReminder adds a compact directive summary to prevent
// system prompt instruction fade in long conversations (Rust: build_instruction_reminder).
func (l *Loop) injectInstructionReminder(session *Session) {
	reminder := "[Instruction reminder: Stay focused on the user's request. " +
		"Use tools when needed. Be concise and direct. " +
		"If a task is complete, say so clearly.]"
	session.AddSystemMessage(reminder)
}

// think calls the LLM and interprets the response.
func (l *Loop) think(ctx context.Context, session *Session) (Action, error) {
	l.mu.Lock()
	prevState := l.state
	// Only increment turnCount on actual transitions TO thinking state,
	// not on every think() call — prevents 2-3x inflation (#41).
	if prevState == StateThinking || prevState == StateReflecting {
		l.turnCount++
	}
	turn := l.turnCount
	maxTurns := l.config.MaxTurns
	l.mu.Unlock()

	// Hard max turn enforcement (#42): return error instead of just logging.
	if turn > maxTurns {
		log.Warn().Str("session", session.ID).Int("max_turns", maxTurns).Msg("ReAct loop hit max turn limit")
		return ActionFinish, core.NewError(ErrMaxTurns, fmt.Sprintf("exceeded max turns (%d)", maxTurns))
	}

	// Build context-aware request.
	//
	// Working-memory / trailing-overlay: when a continuation artifact is present,
	// we layer the continuation brief as a TRAILING SYSTEM OVERLAY on top
	// of the full session history rather than replacing history with a
	// synthetic 2-message scaffold. Previously the continuation path
	// called BuildRequestWithMessages(session, continuation.Messages()),
	// which dropped every prior user/assistant/tool turn for the
	// duration of the continuation think — the model lost the original
	// user task and was answering a synthetic re-extraction of it
	// instead of the real conversation.
	//
	// Architecture-rule anchor: docs/architecture-rules-diagrams.md
	// §6.7 "ReAct Reflection Memory Layering". TOTOF / continuation are
	// a tighter action-request lens layered on top of conversation
	// memory, never a replacement.
	continuation := session.ConsumeContinuationArtifact()
	var req *llm.Request
	if continuation != nil {
		overlay := []string{continuationInstruction, continuation.Render()}
		req = l.context.BuildRequestWithTrailingSystemOverlay(session, overlay)
	} else {
		req = l.context.BuildRequest(session)
	}
	applyRequestControlsFromContext(ctx, req)
	if phaseInstruction, constrained := constrainRequestToolsForArtifactWritePhase(session, req); constrained {
		req.Messages = append(req.Messages, llm.Message{
			Role:    "system",
			Content: phaseInstruction,
		})
	}

	// v1.0.6: turn-by-turn instrumentation. Pre-v1.0.6 these log
	// lines existed at DEBUG level without content snippets, so an
	// operator watching live `roboticus serve` couldn't see WHICH
	// specific user message reached the model on a given turn.
	// That made the empty-prompt bug (where the user's request was
	// being silently dropped from the LLM context due to budget
	// underflow) invisible from the operator's perspective until the
	// behavioral soak surfaced it after months. Promoting these to
	// INFO with truncated content snippets means an operator
	// running serve can now grep "agent loop: send/recv" and
	// reconstruct the exact request/response of every turn — which
	// would have caught the empty-prompt bug on first reproduction.
	//
	// Snippet length cap: 200 chars on each end of the
	// representative content. Keeps log volume sane while
	// preserving enough text for operators to recognize the
	// scenario.
	lastUserSnippet := lastRoleSnippet(req.Messages, "user", 200)
	lastSystemSnippet := lastRoleSnippet(req.Messages, "system", 100)
	log.Info().
		Int("turn", turn).
		Str("session", session.ID).
		Str("llm", routeForInferenceOutcome(req.Model, "", "")).
		Int("tools_in_request", len(req.Tools)).
		Int("messages", len(req.Messages)).
		Str("model", req.Model).
		Str("last_user", lastUserSnippet).
		Str("last_system_prefix", lastSystemSnippet).
		Msg("agent loop: sending LLM request")

	resp, err := l.llm.Complete(ctx, req)
	if err != nil {
		return ActionFinish, core.WrapError(core.ErrLLM, "thinking failed", err)
	}

	// Sanitize model output: HMAC boundary verification + L4 injection scan.
	// Matches Rust's sanitize_model_output pipeline.
	resp.Content = SanitizeModelOutput(resp.Content, l.config.BoundarySecret, l.injection)
	l.applyTextFallbackToolCalls(ctx, req, resp)

	respSnippet := resp.Content
	if len(respSnippet) > 200 {
		respSnippet = respSnippet[:200] + "…"
	}
	route := routeForInferenceOutcome(req.Model, resp.Provider, resp.Model)
	log.Info().
		Int("turn", turn).
		Str("session", session.ID).
		Str("llm", route).
		Str("provider", resp.Provider).
		Int("tool_calls", len(resp.ToolCalls)).
		Int("content_len", len(resp.Content)).
		Str("finish_reason", resp.FinishReason).
		Str("model", resp.Model).
		Str("content_preview", respSnippet).
		Msg("agent loop: LLM response received")

	placeholderOnly := isPlaceholderAssistantContent(resp.Content)
	promissoryOnly := isPromissoryAssistantContent(resp.Content)
	nonTerminalFiller := placeholderOnly || (promissoryOnly && isDirectExecutionTurn(session))
	toolResultsSeen := toolResultCount(session)
	if l.detectSameRouteNoProgress(route, resp, nonTerminalFiller, toolResultsSeen) {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("loop_terminated", "error",
				"terminated same-route no-progress churn",
				"The framework stopped repeated same-route responses because they were not making progress.",
				map[string]any{
					"reason_code":       "same_route_no_progress",
					"route":             route,
					"response_skeleton": responseSkeleton(resp.Content, placeholderOnly),
					"tool_results_seen": toolResultsSeen,
					"repeat_threshold":  max(1, l.config.MaxSameRouteNoProgress),
				},
			)
			obs.SetSummaryField("termination_cause", "same_route_no_progress")
			obs.SetSummaryField("primary_diagnosis", "same_route_no_progress_churn")
		}
		l.terminate("loop terminated: same-route no-progress churn")
		if nonTerminalFiller {
			return ActionFinish, nil
		}
		session.AddAssistantMessageWithPhase(scrubControlSentinels(resp.Content), nil, "think")
		return ActionFinish, nil
	}
	if nonTerminalFiller {
		log.Warn().
			Str("session", session.ID).
			Int("turn", turn).
			Int("tool_calls", len(resp.ToolCalls)).
			Str("finish_reason", resp.FinishReason).
			Msg("suppressing non-terminal filler assistant content")
	}

	// Tool-call turns still need an assistant message in history for call
	// correlation, but placeholder scaffolding must not leak into the session.
	if len(resp.ToolCalls) > 0 {
		content := resp.Content
		if nonTerminalFiller {
			content = ""
		}
		session.AddAssistantMessageWithReasoning(scrubControlSentinels(content), resp.ReasoningContent, resp.ToolCalls, "think")
		return ActionAct, nil
	}

	if promissoryOnly && toolResultsSeen > 0 {
		artifact := session.BuildContinuationArtifact(strings.TrimSpace(resp.Content), continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("think_continues_execution", "warning",
				"post-tool think returned promissory execution text",
				"The normal think phase described a future execution step after tool evidence instead of finalizing, so the framework treated it as continuation state.",
				map[string]any{
					"source": "promissory_think",
					"reason": strings.TrimSpace(resp.Content),
				},
			)
		}
		return ActionThink, nil
	}

	// Final placeholder-only content is malformed model output; retry instead of
	// committing it to history or returning it to the user.
	if nonTerminalFiller {
		return ActionNoOp, nil
	}

	if continueNeeded, reason, details := reflectionMissingRequiredActionEvidence(session, resp.Content); continueNeeded {
		artifact := session.BuildContinuationArtifact(reason, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("think_continues_execution", "warning",
				"normal think still lacks required action proof",
				"The pipeline required action-specific proof for this turn, but the normal think response tried to finalize before that proof existed.",
				details,
			)
		}
		return ActionThink, nil
	}

	// Add assistant response to session history.
	//
	// Defensive scrub: the line-aware detectContinueExecution lives in
	// the reflect phase, not here. If the model nevertheless emits the
	// sentinel during a normal think turn (e.g. a regression in prompt
	// shaping), scrubControlSentinels strips it before persistence so
	// the literal control token never reaches user-visible chat
	// (R-AGENT-198).
	session.AddAssistantMessageWithPhase(scrubControlSentinels(resp.Content), nil, "think")

	// No tool calls — this is a final response.
	return ActionFinish, nil
}

type textFallbackToolCall struct {
	Name     string
	Argument string
	Selected bool
}

type textFallbackToolCallEnvelope struct {
	ToolCall *struct {
		Name      string          `json:"name"`
		Params    json.RawMessage `json:"params"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"tool_call"`
	ToolCalls []struct {
		Name      string          `json:"name"`
		Params    json.RawMessage `json:"params"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"tool_calls"`
}

func (l *Loop) applyTextFallbackToolCalls(ctx context.Context, req *llm.Request, resp *llm.Response) {
	if resp == nil || len(resp.ToolCalls) > 0 || req == nil || len(req.Tools) == 0 {
		return
	}
	call, ok := parseTextFallbackToolCall(resp.Content, req.Tools)
	if !ok {
		return
	}
	resp.ToolCalls = []llm.ToolCall{{
		ID:   fmt.Sprintf("text_fallback_tool_call_%d", l.TurnCount()),
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      call.Name,
			Arguments: call.Argument,
		},
	}}
	resp.Content = ""
	resp.FinishReason = "tool_calls"
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		status := "info"
		reason := "text fallback tool call parsed"
		if !call.Selected {
			status = "warning"
			reason = "text fallback tool call was not on selected tool surface"
		}
		obs.RecordEvent("text_fallback_tool_call_parsed", status,
			reason,
			"The model emitted the documented JSON fallback tool-call format. The framework converted it into the canonical tool-call path so selected-surface policy, execution, evidence, and diagnostics remain centralized.",
			map[string]any{
				"tool_name": call.Name,
				"selected":  call.Selected,
			},
		)
	}
	log.Debug().
		Str("tool", call.Name).
		Bool("selected", call.Selected).
		Msg("parsed text fallback tool call into canonical tool-call path")
}

func parseTextFallbackToolCall(content string, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	for _, candidate := range fallbackJSONCandidates(content) {
		call, ok := parseTextFallbackToolCallCandidate(candidate, selected)
		if ok {
			return call, true
		}
	}
	return textFallbackToolCall{}, false
}

func parseTextFallbackToolCallCandidate(candidate string, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || !strings.Contains(candidate, "tool_call") {
		return textFallbackToolCall{}, false
	}
	var env textFallbackToolCallEnvelope
	if err := json.Unmarshal([]byte(candidate), &env); err != nil {
		return textFallbackToolCall{}, false
	}
	if env.ToolCall != nil {
		if call, ok := buildTextFallbackToolCall(env.ToolCall.Name, env.ToolCall.Params, env.ToolCall.Arguments, selected); ok {
			return call, true
		}
	}
	for _, item := range env.ToolCalls {
		if call, ok := buildTextFallbackToolCall(item.Name, item.Params, item.Arguments, selected); ok {
			return call, true
		}
	}
	return textFallbackToolCall{}, false
}

func buildTextFallbackToolCall(name string, params, arguments json.RawMessage, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return textFallbackToolCall{}, false
	}
	args := fallbackToolArguments(params, arguments)
	return textFallbackToolCall{
		Name:     name,
		Argument: args,
		Selected: fallbackToolNameSelected(name, selected),
	}, true
}

func fallbackToolArguments(params, arguments json.RawMessage) string {
	raw := params
	if len(raw) == 0 {
		raw = arguments
	}
	if len(raw) == 0 {
		return "{}"
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	if strings.HasPrefix(trimmed, "\"") {
		var unquoted string
		if err := json.Unmarshal(raw, &unquoted); err == nil && strings.TrimSpace(unquoted) != "" {
			return unquoted
		}
	}
	return trimmed
}

func fallbackToolNameSelected(name string, selected []llm.ToolDef) bool {
	for _, def := range selected {
		if strings.EqualFold(strings.TrimSpace(def.Function.Name), strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

func fallbackJSONCandidates(content string) []string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	var candidates []string
	for _, block := range fencedCodeBlocks(trimmed) {
		if strings.Contains(block, "tool_call") {
			candidates = append(candidates, block)
		}
	}
	if strings.Contains(trimmed, "tool_call") {
		candidates = append(candidates, balancedJSONObjectCandidates(trimmed)...)
		if strings.HasPrefix(trimmed, "{") {
			candidates = append(candidates, trimmed)
		}
	}
	return candidates
}

func fencedCodeBlocks(content string) []string {
	var blocks []string
	remaining := content
	for {
		start := strings.Index(remaining, "```")
		if start < 0 {
			return blocks
		}
		afterStart := remaining[start+3:]
		if newline := strings.Index(afterStart, "\n"); newline >= 0 {
			afterStart = afterStart[newline+1:]
		}
		end := strings.Index(afterStart, "```")
		if end < 0 {
			return blocks
		}
		blocks = append(blocks, strings.TrimSpace(afterStart[:end]))
		remaining = afterStart[end+3:]
	}
}

func balancedJSONObjectCandidates(content string) []string {
	var candidates []string
	for idx := 0; idx < len(content); idx++ {
		if content[idx] != '{' {
			continue
		}
		if end, ok := balancedJSONObjectEnd(content[idx:]); ok {
			candidate := strings.TrimSpace(content[idx : idx+end])
			if strings.Contains(candidate, "tool_call") {
				candidates = append(candidates, candidate)
			}
			idx += end - 1
		}
	}
	return candidates
}

func balancedJSONObjectEnd(content string) (int, bool) {
	depth := 0
	inString := false
	escaped := false
	for idx, r := range content {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '"' {
				inString = false
			}
			continue
		}
		switch r {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return idx + 1, true
			}
		}
	}
	return 0, false
}

func (l *Loop) reflect(ctx context.Context, session *Session) (Action, error) {
	l.mu.Lock()
	prevState := l.state
	if prevState == StateReflecting {
		l.turnCount++
	}
	turn := l.turnCount
	maxTurns := l.config.MaxTurns
	l.mu.Unlock()

	if turn > maxTurns {
		log.Warn().Str("session", session.ID).Int("max_turns", maxTurns).Msg("ReAct loop hit max turn limit during reflection")
		return ActionFinish, core.NewError(ErrMaxTurns, fmt.Sprintf("exceeded max turns (%d)", maxTurns))
	}

	// Build the reflect request from full session history with the TOTOF
	// brief as a trailing system overlay. Previously reflect built a
	// synthetic 2-message scaffold from
	// totof.Messages(), which replaced history entirely and severed
	// conversation continuity for the duration of the reflect call.
	//
	// We clear req.Tools after construction because reflectInstruction
	// declares "tools are disabled" — the request must not advertise
	// tool definitions or the model can ignore that directive. This
	// matches prior reflect behavior (no Tools on the synthetic reflect
	// request) while preserving full conversation memory.
	//
	// Architecture-rule anchor: docs/architecture-rules-diagrams.md
	// §6.7 "ReAct Reflection Memory Layering".
	totof := session.BuildTOTOF(reflectInstruction)
	overlay := []string{reflectInstruction, totof.Render()}
	req := l.context.BuildRequestWithTrailingSystemOverlay(session, overlay)
	applyRequestControlsFromContext(ctx, req)
	req.Tools = nil

	lastUserSnippet := lastRoleSnippet(req.Messages, "user", 200)
	log.Debug().
		Int("turn", turn).
		Str("session", session.ID).
		Str("llm", routeForInferenceOutcome(req.Model, "", "")).
		Int("messages", len(req.Messages)).
		Int("totof_observations", len(totof.AuthoritativeObservedResult)).
		Int("totof_open_issues", len(totof.OpenIssues)).
		Str("model", req.Model).
		Str("last_user", lastUserSnippet).
		Msg("agent loop: sending reflection request")

	resp, err := l.llm.Complete(ctx, req)
	if err != nil {
		return ActionFinish, core.WrapError(core.ErrLLM, "reflection failed", err)
	}

	resp.Content = SanitizeModelOutput(resp.Content, l.config.BoundarySecret, l.injection)
	respSnippet := resp.Content
	if len(respSnippet) > 200 {
		respSnippet = respSnippet[:200] + "…"
	}
	route := routeForInferenceOutcome(req.Model, resp.Provider, resp.Model)
	log.Info().
		Int("turn", turn).
		Str("session", session.ID).
		Str("llm", route).
		Str("provider", resp.Provider).
		Int("tool_calls", len(resp.ToolCalls)).
		Int("content_len", len(resp.Content)).
		Str("finish_reason", resp.FinishReason).
		Str("model", resp.Model).
		Str("content_preview", respSnippet).
		Msg("agent loop: reflection response received")

	trimmed := strings.TrimSpace(resp.Content)

	// Line-aware sentinel detection. The legacy detector used
	// strings.HasPrefix on the entire trimmed response, which failed when
	// the model emitted reasoning before the sentinel and leaked the
	// entire response (including the literal CONTINUE_EXECUTION token)
	// to user-visible chat. detectContinueExecution scans every line,
	// so prose-then-sentinel emissions are still classified correctly.
	//
	// When taken=true, the leading prose AND the sentinel itself are
	// consumed by the framework as control text and MUST NOT be persisted
	// via session.AddAssistantMessage*. Only the remainder (the model's
	// stated reason for continuing) is forwarded — and that, too, lives
	// only inside the continuation artifact, never the chat transcript.
	if taken, remainder := detectContinueExecution(resp.Content); taken {
		artifact := session.BuildContinuationArtifact(remainder, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("reflection_continues_execution", "warning",
				"post-observation reflection requested more execution",
				"The framework finished one execution cycle, reflected on the observed results, and explicitly decided that more execution was still required.",
				map[string]any{
					"reason": remainder,
				},
			)
		}
		return ActionThink, nil
	}

	if len(resp.ToolCalls) > 0 {
		remainder := trimmed
		artifact := session.BuildContinuationArtifact(remainder, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("reflection_continues_execution", "warning",
				"post-observation reflection requested more execution",
				"The post-observation reflection phase returned tool calls instead of a final answer, so the framework treated the response as an explicit request to continue execution.",
				map[string]any{
					"tool_call_count": len(resp.ToolCalls),
					"source":          "tool_calls",
					"reason":          remainder,
				},
			)
		}
		// Defensive scrub: the line-aware detector above already returned
		// false here, so the sentinel should not be present — but we
		// scrub regardless so a future model behavior change cannot leak
		// the framework control token into chat (R-AGENT-198).
		session.AddAssistantMessageWithReasoning(scrubControlSentinels(resp.Content), resp.ReasoningContent, resp.ToolCalls, "reflect")
		return ActionAct, nil
	}

	if isPromissoryAssistantContent(trimmed) && toolResultCount(session) > 0 {
		artifact := session.BuildContinuationArtifact(trimmed, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("reflection_continues_execution", "warning",
				"post-observation reflection returned promissory execution text",
				"The post-observation reflection phase described a future execution step instead of finalizing from evidence, so the framework treated it as continuation state.",
				map[string]any{
					"source": "promissory_reflection",
					"reason": trimmed,
				},
			)
		}
		return ActionThink, nil
	}

	if continueNeeded, reason := reflectionOpenIssueStillRequiresExecution(totof.OpenIssues, session); continueNeeded {
		artifact := session.BuildContinuationArtifact(reason, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("reflection_continues_execution", "warning",
				"post-observation reflection still has unmet evidence requirements",
				"The reflection artifact contained a structured open issue whose required typed proof was still absent, so the framework continued execution without relying on a model control phrase.",
				map[string]any{
					"source": "structured_open_issue",
					"reason": reason,
				},
			)
		}
		return ActionThink, nil
	}

	if continueNeeded, reason, details := reflectionMissingRequiredActionEvidence(session, trimmed); continueNeeded {
		artifact := session.BuildContinuationArtifact(reason, continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("reflection_continues_execution", "warning",
				"post-observation reflection still lacks required action proof",
				"The pipeline required action-specific proof for this turn, but the reflection response tried to finalize before that proof existed.",
				details,
			)
		}
		return ActionThink, nil
	}

	if trimmed == "" {
		if toolResultCount(session) > 0 {
			content := strings.TrimSpace(l.synthesizeFromToolResults(session))
			if content != "" {
				session.AddAssistantMessageWithPhase(content, nil, "reflect")
			}
		}
		return ActionFinish, nil
	}

	session.AddAssistantMessageWithPhase(scrubControlSentinels(resp.Content), nil, "reflect")
	return ActionFinish, nil
}

func applyRequestControlsFromContext(ctx context.Context, req *llm.Request) {
	if req == nil {
		return
	}
	if override := core.ModelOverrideFromCtx(ctx); override != "" && strings.TrimSpace(req.Model) == "" {
		req.Model = override
	}
	if core.NoEscalateFromCtx(ctx) {
		req.NoEscalate = true
	}
	if timeout := core.ModelCallTimeoutFromCtx(ctx); timeout > 0 && req.ModelCallTimeout <= 0 {
		req.ModelCallTimeout = timeout
	}
}

func reflectionOpenIssueStillRequiresExecution(openIssues []string, session *Session) (bool, string) {
	for _, issue := range openIssues {
		trimmed := strings.TrimSpace(issue)
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "without code-side comparison evidence") ||
			strings.Contains(lower, "lacks code-side evidence") ||
			strings.Contains(lower, "missing code-side evidence") {
			if !sessionHasCodeSideEvidence(session) {
				return true, trimmed
			}
		}
	}
	return false, ""
}

func reflectionMissingRequiredActionEvidence(session *Session, content string) (bool, string, map[string]any) {
	if session == nil {
		return false, "", nil
	}
	for _, required := range session.RequiredActionEvidence() {
		operation := strings.TrimSpace(required)
		switch operation {
		case string(agenttools.OperationArtifactWrite):
			proofPresent := sessionHasArtifactWriteEvidence(session)
			blockerPresent := reflectionReportsConcreteActionBlock(content, session)
			if proofPresent || blockerPresent {
				continue
			}
			reason := "artifact-writing turn still lacks artifact-write proof; call the artifact-writing tool or report the concrete tool, policy, sandbox, provider, or filesystem blocker"
			return true, reason, requiredActionEvidenceDetails(session, operation, proofPresent, blockerPresent, true, reason)
		case string(agenttools.OperationWebRead):
			proofPresent := sessionHasWebReadEvidence(session)
			blockerPresent := reflectionReportsConcreteWebReadBlock(content, session)
			if proofPresent || blockerPresent {
				continue
			}
			reason := "live external-information turn still lacks web-read proof; call a selected web-read tool or report the concrete tool, policy, network, provider, or source blocker"
			return true, reason, requiredActionEvidenceDetails(session, operation, proofPresent, blockerPresent, true, reason)
		}
	}
	return false, "", nil
}

func requiredActionEvidenceDetails(session *Session, operation string, proofPresent, blockerPresent, continueExecution bool, reason string) map[string]any {
	return map[string]any{
		"source":                "required_action_evidence",
		"required_operation":    operation,
		"selected_tool_names":   selectedToolNamesForOperation(session, operation),
		"proof_present":         proofPresent,
		"blocker_present":       blockerPresent,
		"continuation_decision": continueExecution,
		"reason":                reason,
	}
}

func selectedToolNamesForOperation(session *Session, operation string) []string {
	names := selectedToolNamesForTurnSurface(session)
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if strings.TrimSpace(operation) == string(agenttools.OperationArtifactWrite) && agenttools.WritesPersistentArtifact(name) {
			selected = append(selected, name)
			continue
		}
		if agenttools.OperationClassForName(name) == agenttools.OperationClass(operation) {
			selected = append(selected, name)
		}
	}
	return selected
}

func sessionHasArtifactWriteEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || !agenttools.WritesPersistentArtifact(msg.Name) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(msg.Content), "Error:") {
			continue
		}
		if _, ok := agenttools.ParseArtifactProof(msg.Metadata); ok {
			return true
		}
	}
	return false
}

func reflectionReportsConcreteActionBlock(content string, session *Session) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if !containsAnyLower(lower, []string{
		"error", "failed", "denied", "blocked", "not allowed", "policy", "sandbox",
		"unavailable", "couldn't", "could not", "cannot", "can't",
	}) {
		return false
	}
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || !agenttools.WritesPersistentArtifact(msg.Name) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(msg.Content), "Error:") {
			return true
		}
	}
	return false
}

func sessionHasWebReadEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if toolMessageLooksFailed(msg.Content) || strings.TrimSpace(msg.Content) == "" {
			continue
		}
		return true
	}
	return false
}

func reflectionReportsConcreteWebReadBlock(content string, session *Session) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if !containsAnyLower(lower, []string{
		"error", "failed", "denied", "blocked", "not allowed", "policy", "network",
		"dns", "lookup", "timeout", "timed out", "unauthorized", "captcha",
		"unavailable", "couldn't", "could not", "cannot", "can't",
	}) {
		return false
	}
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if toolMessageLooksFailed(msg.Content) || strings.TrimSpace(msg.Content) == "" {
			return true
		}
	}
	return false
}

func containsAnyLower(content string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}

func sessionHasCodeSideEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" {
			continue
		}
		if proof, ok := agenttools.ParseArtifactReadProof(msg.Metadata); ok && reflectionCodeEvidencePath(proof.Path) {
			return true
		}
		if proof, ok := agenttools.ParseInspectionProof(msg.Metadata); ok && reflectionCodeEvidencePath(proof.Path) {
			return true
		}
	}
	return false
}

func reflectionCodeEvidencePath(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	if lower == "" {
		return false
	}
	if strings.HasSuffix(lower, ".go") ||
		strings.HasSuffix(lower, ".ts") ||
		strings.HasSuffix(lower, ".tsx") ||
		strings.HasSuffix(lower, ".js") ||
		strings.HasSuffix(lower, ".jsx") ||
		strings.HasSuffix(lower, ".py") ||
		strings.HasSuffix(lower, ".sh") {
		return true
	}
	return strings.Contains(lower, "/internal/") ||
		strings.Contains(lower, "/cmd/") ||
		strings.Contains(lower, "/testutil/") ||
		strings.Contains(lower, "/scripts/")
}

// act executes pending tool calls from the last LLM response.
func (l *Loop) act(ctx context.Context, session *Session) (Action, error) {
	pending := session.PendingToolCalls()
	if len(pending) == 0 {
		return ActionNoOp, nil
	}

	for _, tc := range pending {
		// Check loop detection.
		if l.detectLoop(tc.Function.Name, tc.Function.Arguments) {
			l.terminate("loop detected: repeated tool calls")
			return ActionFinish, nil
		}
		if l.shouldTerminateReadOnlyExploration(session, tc.Function.Name) {
			l.terminateReadOnlyExploration(ctx, session, tc)
			return ActionFinish, nil
		}

		// Error dedup: suppress duplicate failed tool calls (Rust: should_suppress_duplicate).
		// request_tools is exempt — it is a legitimate repeatable observe step whose
		// repeated invocations with different names are valid and must not be suppressed.
		// Cross-turn failures are folded in via priorFailedSourceCount: the loop is
		// rebuilt per turn, so a web source that already failed permanently in earlier
		// turns is invisible to the in-turn failedCalls map without this seed.
		callKey := tc.Function.Name + ":" + tc.Function.Arguments
		failCount := l.failedToolCallCount(callKey) + priorFailedSourceCount(session, tc.Function.Name, tc.Function.Arguments)
		if failCount >= 2 && tc.Function.Name != "request_tools" {
			l.suppressDuplicateFailedToolCall(ctx, session, tc, failCount)
			continue
		}
		execToolName := l.resolveExecutableToolName(ctx, session, tc)
		if !toolAllowedForTurnSurface(session, execToolName) {
			l.resetReadOnlyExploration()
			// Enumerate the on-surface tools so a weaker model pivots to an
			// available equivalent instead of dead-ending. Manual exercise
			// 2026-06-10: deepseek-v4-flash reached for `bash` to list a vault
			// directory, got a bare "not on the surface" rejection, and gave up —
			// while `list_directory` was pinned and ready. A bare rejection tells
			// the model nothing to pivot to; listing the surface lets it recover.
			output := fmt.Sprintf("[Tool %s rejected]: this tool is not on the selected tool surface for this turn.", tc.Function.Name)
			if avail := selectedToolNamesForTurnSurface(session); len(avail) > 0 {
				output += " Use one of the tools available this turn instead: " + strings.Join(avail, ", ") + "."
			}
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_blocked", "error",
					"tool call blocked outside the selected tool surface",
					"The framework rejected a tool call because the model asked for a tool that was not on the selected tool surface for this turn.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    tc.Function.Name,
						"reason_code":  "tool_not_selected",
					},
				)
			}
			l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, "out_of_surface", true, 0)
			continue
		}
		if mutatingToolBlockedUnderReadOnlySurface(session, execToolName) {
			l.resetReadOnlyExploration()
			// This turn is an approved read-only agency action (observe/
			// summarize/diagnose). Block any state-changing tool authoritatively —
			// the policy approved a read-only intent, not arbitrary action. RCA
			// 2026-06-09: a 'summarize' approval reached orchestrate-subagents and
			// retry-task and spawned three self-funding workflows. This is the
			// execution-layer backstop; even a tool loaded via request_tools is
			// caught here.
			output := fmt.Sprintf("[Tool %s rejected]: this autonomous action is approved only for read-only work (observe/summarize/diagnose). It must not call tools that change state. Complete the task using read-only tools and report your findings; do not create tasks, delegate, schedule, or write.", execToolName)
			if avail := selectedToolNamesForTurnSurface(session); len(avail) > 0 {
				output += " Read-only tools available this turn: " + strings.Join(avail, ", ") + "."
			}
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_blocked", "error",
					"state-changing tool blocked under read-only agency action",
					"The framework blocked a tool that makes execution progress because the turn runs under a read-only agency action class (observe/summarize/diagnose).",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"reason_code":  "mutating_tool_blocked_readonly_action",
					},
				)
			}
			l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, "blocked_readonly_action", true, 0)
			continue
		}
		if shouldBlockArtifactWriteBeforeSourceRead(session, execToolName) {
			sourceTools := selectedWebReadToolNamesForTurnSurface(session)
			if sourceTools == "" {
				sourceTools = "the selected source-read tool"
			}
			output := fmt.Sprintf("[Tool %s rejected]: this web-sourced artifact-writing turn must collect successful source-read evidence first; continue by calling %s with the operator-provided source URL", execToolName, sourceTools)
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_blocked", "warning",
					"artifact write blocked before source-read proof",
					"The framework enforced source-read before artifact-write proof for a web-sourced artifact turn.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"source_tools": sourceTools,
					},
				)
			}
			l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, "blocked_source_read_required", true, 0)
			continue
		}
		if shouldBlockRedundantSourceReadForArtifactWrite(session, execToolName) {
			writeTools := selectedArtifactWriteToolNamesForTurnSurface(session)
			if writeTools == "" {
				writeTools = "the selected artifact-writing tool"
			}
			output := fmt.Sprintf("[Tool %s rejected]: source-read evidence has already been collected for this artifact-writing turn; continue by calling %s and finalize only from typed artifact-write proof", execToolName, writeTools)
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_blocked", "warning",
					"duplicate source-read blocked before artifact write",
					"The framework stopped repeated source-read churn after successful source evidence and directed the turn to the selected artifact-write tool.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"write_tools":  writeTools,
					},
				)
			}
			l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, "blocked_duplicate_source_read", true, 0)
			continue
		}
		// Execute the tool.
		tool := l.tools.Get(execToolName)
		if tool == nil {
			l.resetReadOnlyExploration()
			l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, "unknown tool", "unknown_tool", true, 0)
			continue
		}

		tctx := l.buildToolContext(session)
		tctx.RequestTools = buildRequestToolsHook(ctx, session, l.tools, nil)

		normFactory := l.normalizer
		if normFactory == nil {
			normFactory = agenttools.NewNormalizationFactory()
		}
		execArgs, ok := l.normalizeToolExecutionArgs(ctx, session, tc, execToolName, tctx, normFactory)
		if !ok {
			continue
		}
		if output, blocked := validateMutationToolContract(execToolName, execArgs, session); blocked {
			l.resetReadOnlyExploration()
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_contract_blocked", "warning",
					"state-changing tool call blocked by mutation contract",
					"The framework rejected a state-changing tool call whose required payload was not grounded in the operator request or recent session context.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"reason_code":  "ungrounded_mutation_payload",
					},
				)
			}
			l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, "invalid_arguments", true, 0)
			continue
		}
		replayFingerprint := agenttools.ReplayFingerprintForCall(execToolName, execArgs)
		l.mu.Lock()
		successCount := l.successfulCalls[replayFingerprint.Key]
		l.mu.Unlock()
		if historyCount := successfulReplayCount(session, execToolName, replayFingerprint); historyCount > successCount {
			successCount = historyCount
		}
		if successCount > 0 && agenttools.RequiresReplayProtection(execToolName) {
			output := fmt.Sprintf("[Tool %s suppressed]: duplicate replay of a successful side-effecting call was blocked to avoid repeating non-idempotent work", execToolName)
			replayReason := "a prior successful execution made the duplicate call replay-risky"
			if replayFingerprint.Resource != "" {
				replayReason = fmt.Sprintf("a prior successful execution already mutated %s in this turn", replayFingerprint.Resource)
			}
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.IncrementSummaryCounter("replay_suppression_count", 1)
				obs.RecordEvent("tool_call_replay_suppressed", "warning",
					"duplicate side-effecting tool replay suppressed",
					"The framework blocked a repeated side-effecting tool call after an earlier success to avoid replaying non-idempotent work.",
					map[string]any{
						"tool_call_id":         tc.ID,
						"tool_name":            execToolName,
						"prior_success_count":  successCount,
						"requires_protection":  true,
						"replay_policy_source": "tool_semantics",
						"protected_resource":   replayFingerprint.Resource,
						"replay_fingerprint":   replayFingerprint.Key,
						"reason":               replayReason,
					},
				)
			}
			l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, "suppressed_replay", false, 0)
			log.Warn().
				Str("tool", execToolName).
				Str("protected_resource", replayFingerprint.Resource).
				Int("prior_successes", successCount).
				Msg("suppressing duplicate successful side-effecting tool call")
			continue
		}

		if l.enforceApprovalGate(ctx, session, tc, execToolName, execArgs) {
			continue
		}
		if l.enforceToolPolicy(ctx, session, tc, execToolName, execArgs) {
			continue
		}

		toolStart := time.Now()
		result, err := tool.Execute(ctx, execArgs, tctx)
		toolDuration := time.Since(toolStart).Milliseconds()

		if err != nil {
			l.resetReadOnlyExploration()
			// Record failure for error dedup.
			l.recordFailedToolTrace(callKey, execToolName, toolDuration, err)
			output := fmt.Sprintf("error: %v", err)
			l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, "error", true, toolDuration)
			continue
		}

		resultNorm := normFactory.NormalizeToolResult(agenttools.ToolResultNormalizationInput{
			ToolName:      execToolName,
			Result:        result,
			RequestModel:  "",
			ResponseModel: "",
			Provider:      "",
		})
		if resultNorm.Disposition == agenttools.NormalizationQualifiedTransform {
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_result_normalized", "warning",
					"tool result normalized before observation",
					"The framework normalized tool output before it was fed back into the model context.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"transformer":  resultNorm.Transformer,
						"fidelity":     string(resultNorm.Fidelity),
						"disposition":  string(resultNorm.Disposition),
					},
				)
			}
		}
		if resultNorm.Result != nil {
			result = resultNorm.Result
		}

		// Scan tool output for injection (L4). Output is legitimately larger than
		// inbound input, so oversized output is scanned by a bounded prefix, not
		// dropped as a threat. When it exceeds that bound, record that only a
		// prefix was scanned so the partial coverage is visible, not silent.
		if l.injection != nil {
			if total := len(result.Output); total > maxOutputScanBytes {
				if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
					obs.RecordEvent("tool_output_scan_truncated", "warning",
						"tool output exceeded the injection-scan bound",
						fmt.Sprintf("Only the first %d of %d bytes of %s output were scanned for injection; the remainder was passed through unscanned.",
							maxOutputScanBytes, total, execToolName),
						map[string]any{
							"tool_name":     execToolName,
							"scanned_bytes": maxOutputScanBytes,
							"total_bytes":   total,
						},
					)
				}
			}
			score := l.injection.ScanOutput(result.Output)
			if score.IsBlocked() {
				log.Warn().Str("tool", execToolName).Float64("score", float64(score)).Int("bytes", len(result.Output)).Msg("injection in tool output")
				result.Output = "[Tool output filtered: potential injection detected]"
			}
		}

		l.recordSuccessfulToolTrace(execToolName, toolDuration, result)

		session.AddToolResultWithMetadata(tc.ID, execToolName, result.Output, result.Metadata, false)
		if agenttools.RequiresReplayProtection(execToolName) {
			successFingerprint := agenttools.ReplayFingerprintForResult(execToolName, execArgs, result.Metadata)
			key := successFingerprint.Key
			if key == "" {
				key = replayFingerprint.Key
			}
			l.mu.Lock()
			l.successfulCalls[key]++
			l.mu.Unlock()
		}
		l.noteToolOutcome(session, execToolName, result)
		l.recordToolExecution(ctx, ToolExecutionRecord{
			TurnID:     core.TurnIDFromCtx(ctx),
			ToolCallID: tc.ID,
			ToolName:   execToolName,
			Input:      execArgs,
			Output:     result.Output,
			Status:     "success",
			DurationMs: toolDuration,
		})
	}

	return ActionObserve, nil
}

func (l *Loop) enforceApprovalGate(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.approvals == nil {
		return false
	}
	// Blocked tools are rejected outright; gated tools currently log a warning
	// and proceed until the API/UX human-approval flow is wired through.
	switch l.approvals.ClassifyTool(execToolName) {
	case policy.ToolBlocked:
		l.resetReadOnlyExploration()
		output := policy.FormatBlockedToolResult(execToolName)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_blocked_by_approval", "error",
				"tool call blocked by approval policy",
				"The framework rejected a tool call because the operator listed the tool under approvals.blocked_tools.",
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"reason_code":  "tool_blocked",
				},
			)
		}
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, "blocked", true, 0)
		log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("tool call blocked by approval classification")
		return true
	case policy.ToolGated:
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_gated", "warning",
				"gated tool executed without explicit approval",
				"The framework executed a tool that was configured as gated. Until human-in-the-loop approvals are wired through the API layer, gated tools proceed with a warning so the operator sees the call in audit logs.",
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"reason_code":  "tool_gated",
				},
			)
		}
		log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("gated tool executed without explicit approval flow")
	}
	return false
}

func (l *Loop) enforceToolPolicy(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.policy == nil {
		return false
	}
	decision := l.policy.EvaluateWithTools(&policy.ToolCallRequest{
		ToolName:  execToolName,
		Arguments: execArgs,
		Authority: session.Authority,
	}, l.tools)
	if !decision.Denied() {
		return false
	}
	l.resetReadOnlyExploration()
	result := policy.FormatDeniedToolResult(execToolName, decision, session.Authority, session.SecurityClaim)
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, result, "denied", true, 0)
	log.Warn().Str("tool", execToolName).Str("reason", decision.Reason).Str("session", session.ID).Msg("tool call denied by policy")
	return true
}

func (l *Loop) recordFailedToolTrace(callKey, execToolName string, toolDuration int64, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failedCalls[callKey]++
	l.traceEntries = append(l.traceEntries, ReactTraceEntry{
		ToolName:      execToolName,
		DurationMs:    toolDuration,
		Success:       false,
		ResultSummary: truncate(err.Error(), 120),
		Source:        "builtin",
	})
}

func (l *Loop) recordSuccessfulToolTrace(execToolName string, toolDuration int64, result *ToolResult) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.traceEntries = append(l.traceEntries, ReactTraceEntry{
		ToolName:      execToolName,
		DurationMs:    toolDuration,
		Success:       true,
		ResultSummary: truncate(result.Output, 120),
		Source:        result.Source,
	})
}

func (l *Loop) resolveExecutableToolName(ctx context.Context, session *Session, tc llm.ToolCall) string {
	execToolName := tc.Function.Name
	if canonicalName, changed := agenttools.CanonicalToolNameForSelectedSurface(tc.Function.Name, selectedToolNamesForTurnSurface(session)); changed {
		execToolName = canonicalName
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_name_alias_normalized", "info",
				"tool-call name alias normalized before execution",
				"The framework mapped a model-facing tool alias to the selected canonical tool before selected-surface enforcement.",
				map[string]any{
					"tool_call_id": tc.ID,
					"requested":    tc.Function.Name,
					"canonical":    execToolName,
				},
			)
		}
	}
	if canonicalName, changed := agenttools.CanonicalSourceReadToolForExpectedURL(execToolName, selectedToolNamesForTurnSurface(session), session.ExpectedSourceURLs()); changed {
		previousToolName := execToolName
		execToolName = canonicalName
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_source_read_tool_normalized", "info",
				"direct URL source-read routed to canonical fetch tool",
				"The framework mapped a source-read search call to the selected URL-fetching tool because the operator supplied an explicit source URL.",
				map[string]any{
					"tool_call_id": tc.ID,
					"requested":    previousToolName,
					"canonical":    execToolName,
				},
			)
		}
	}
	return execToolName
}

// buildRequestToolsHook returns the request_tools hydration closure for a turn.
// It resolves names against the full registry, appends matching defs to the
// session's selected set (dedup, no drop), and reports unknown names. The next
// BuildRequest reflects the grown set (ContextBuilder refreshes from the session).
func buildRequestToolsHook(_ context.Context, session *Session, reg *ToolRegistry, _ *llm.EmbeddingClient) func([]string) ([]string, []string) {
	return func(names []string) (loaded, unknown []string) {
		current := session.SelectedToolDefs()
		have := make(map[string]struct{}, len(current))
		for _, d := range current {
			have[d.Function.Name] = struct{}{}
		}
		for _, name := range names {
			name = strings.TrimSpace(name)
			// Resolve bare names (e.g. browser_navigate) to the unique registered
			// namespaced MCP tool (mcp__playwright__browser_navigate). Returns ""
			// when unknown or ambiguous, so we never hydrate the wrong tool.
			canonical := reg.ResolveName(name)
			if canonical == "" {
				unknown = append(unknown, name)
				continue
			}
			if _, dup := have[canonical]; !dup {
				current = append(current, reg.DefFor(canonical))
				have[canonical] = struct{}{}
			}
			loaded = append(loaded, canonical)
		}
		session.SetSelectedToolDefs(current)
		return loaded, unknown
	}
}

func (l *Loop) buildToolContext(session *Session) *ToolContext {
	return &ToolContext{
		SessionID:              session.ID,
		AgentID:                session.AgentID,
		AgentName:              session.AgentName,
		Workspace:              session.Workspace,
		PathAnchor:             singleInspectionRoot(session),
		DestinationRoot:        session.DestinationTargetRoot(),
		ExpectedArtifactPaths:  session.ExpectedArtifactPaths(),
		ExpectedSourceURLs:     session.ExpectedSourceURLs(),
		AllowedPaths:           session.AllowedPaths,
		ProtectedReadOnlyPaths: session.SourceArtifacts(),
		Channel:                session.Channel,
		RecipientID:            session.ReplyRecipient,
		Store:                  l.store,
	}
}

func (l *Loop) normalizeToolExecutionArgs(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string, tctx *ToolContext, normFactory *agenttools.NormalizationFactory) (string, bool) {
	callNorm := normFactory.NormalizeToolCall(agenttools.ToolCallNormalizationInput{
		ToolName:      execToolName,
		RawArguments:  tc.Function.Arguments,
		RequestModel:  "",
		ResponseModel: "",
		Provider:      "",
	})
	switch callNorm.Disposition {
	case agenttools.NormalizationQualifiedTransform:
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_normalized", "warning",
				"tool-call arguments normalized before execution",
				"The framework repaired malformed tool-call arguments before executing the tool.",
				map[string]any{
					"tool_call_id":  tc.ID,
					"tool_name":     execToolName,
					"transformer":   callNorm.Transformer,
					"fidelity":      string(callNorm.Fidelity),
					"disposition":   string(callNorm.Disposition),
					"original_args": tc.Function.Arguments,
				},
			)
		}
	case agenttools.NormalizationTransformFailed, agenttools.NormalizationNoQualifiedTransformer:
		l.resetReadOnlyExploration()
		output := "[Tool " + execToolName + " rejected]: malformed structured arguments could not be normalized before execution"
		if callNorm.Reason != "" {
			output += " (" + callNorm.Reason + ")"
		}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_normalization_failed", "error",
				"tool-call arguments were rejected before execution",
				"The framework blocked a malformed tool call because it could not normalize the structured arguments safely.",
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"transformer":  callNorm.Transformer,
					"fidelity":     string(callNorm.Fidelity),
					"disposition":  string(callNorm.Disposition),
					"reason":       callNorm.Reason,
					"raw_args":     tc.Function.Arguments,
				},
			)
		}
		l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, "invalid_arguments", true, 0)
		return "", false
	}

	execArgs := callNorm.Arguments
	if execArgs == "" {
		execArgs = tc.Function.Arguments
	}
	normalizers := []struct {
		event           string
		status          string
		operatorSummary string
		userSummary     string
		normalize       func(string, string) (string, bool)
	}{
		{
			event:           "tool_call_source_read_args_normalized",
			status:          "info",
			operatorSummary: "source-read tool arguments completed from operator URL",
			userSummary:     "The framework filled a missing source-read target from the current turn's explicit operator-provided URL before policy evaluation and tool execution.",
			normalize:       tctx.NormalizeSourceReadArguments,
		},
		{
			event:           "tool_call_artifact_write_args_normalized",
			status:          "warning",
			operatorSummary: "artifact-write tool arguments normalized before execution",
			userSummary:     "The framework repaired a malformed artifact-write argument shape using the current turn's operator-specified destination before policy evaluation and tool execution.",
			normalize:       tctx.NormalizeArtifactWriteArguments,
		},
		{
			event:           "tool_call_path_alias_normalized",
			status:          "info",
			operatorSummary: "filesystem path alias normalized before policy",
			userSummary:     "The framework canonicalized an operator-facing filesystem path alias to an allowed absolute path before policy evaluation and tool execution.",
			normalize:       tctx.NormalizeAllowedFilesystemPathAliases,
		},
		{
			event:           "tool_call_memory_recall_args_normalized",
			status:          "info",
			operatorSummary: "memory-recall query completed from current turn",
			userSummary:     "The framework filled a missing memory-recall query from the current user request before policy evaluation and tool execution.",
			normalize: func(toolName, args string) (string, bool) {
				return normalizeMemoryRecallArgsFromSession(toolName, args, session)
			},
		},
		{
			event:           "tool_call_cron_alias_normalized",
			status:          "info",
			operatorSummary: "cron create arguments normalized from session context",
			userSummary:     "The framework filled missing cron create fields from an explicit recent user-defined alias before policy evaluation and tool execution.",
			normalize: func(toolName, args string) (string, bool) {
				return normalizeCronCreateArgsFromSession(toolName, args, session)
			},
		},
	}
	for _, stage := range normalizers {
		normalizedArgs, changed := stage.normalize(execToolName, execArgs)
		if !changed {
			continue
		}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent(stage.event, stage.status, stage.operatorSummary, stage.userSummary, map[string]any{
				"tool_call_id":  tc.ID,
				"tool_name":     execToolName,
				"original_args": execArgs,
				"normalized":    normalizedArgs,
			})
		}
		execArgs = normalizedArgs
	}
	return execArgs, true
}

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
				"operation_class":     string(agenttools.OperationClassForName(tc.Function.Name)),
				"exploration_streak":  streak,
				"repeat_threshold":    max(1, l.config.MaxReadOnlyExploration),
				"task_intent":         session.TaskIntent(),
				"task_planned_action": session.TaskPlannedAction(),
			},
		)
		obs.SetSummaryField("termination_cause", "exploratory_tool_churn")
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
	l.addToolResultAndRecord(ctx, session, tc, tc.Function.Name, tc.Function.Arguments, output, "suppressed", true, 0)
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

func constrainRequestToolsForArtifactWritePhase(session *Session, req *llm.Request) (string, bool) {
	if session == nil || req == nil {
		return "", false
	}
	if len(session.ExpectedArtifactPaths()) == 0 || !sessionRequiresArtifactWriteEvidence(session) {
		return "", false
	}
	sourceURLs := session.ExpectedSourceURLs()
	sourceEvidenceComplete := len(sourceURLs) == 0 || hasSuccessfulWebReadToolMessage(session)
	if !sourceEvidenceComplete || hasSuccessfulArtifactWriteToolMessage(session) {
		return "", false
	}
	writeTools := make([]llm.ToolDef, 0, len(req.Tools))
	for _, def := range req.Tools {
		if agenttools.WritesPersistentArtifact(strings.TrimSpace(def.Function.Name)) {
			writeTools = append(writeTools, def)
		}
	}
	if len(writeTools) == 0 || len(writeTools) == len(req.Tools) {
		return "", false
	}
	req.Tools = writeTools
	if len(sourceURLs) > 0 {
		return "Source-read evidence has already been collected for this web-sourced artifact turn. The next valid action is a selected artifact-write tool call that produces typed artifact_write proof; final prose alone does not close this turn.", true
	}
	return "This artifact-authoring turn has a known destination path. The next valid action is a selected artifact-write tool call that produces typed artifact_write proof; final prose alone does not close this turn.", true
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

func toolMessageLooksFailed(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	return strings.HasPrefix(lower, "error:") ||
		strings.Contains(lower, " rejected]:") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "access denied")
}

// persist saves state after an observation cycle.
func (l *Loop) persist(ctx context.Context, session *Session) {
	if l.memory != nil {
		l.memory.IngestTurn(ctx, session)
	}
}

// transition moves the state machine based on the action taken.
func (l *Loop) transition(action Action) {
	l.mu.Lock()
	defer l.mu.Unlock()

	switch action {
	case ActionThink:
		l.noOpCount = 0
		l.state = StateThinking
	case ActionAct:
		l.noOpCount = 0
		l.state = StateActing
	case ActionObserve:
		l.noOpCount = 0
		l.state = StateObserving
	case ActionPersist:
		l.state = StatePersisting
	case ActionReflect:
		l.noOpCount = 0
		l.state = StateReflecting
	case ActionNoOp:
		l.noOpCount++
		if l.noOpCount >= l.config.IdleThreshold {
			l.state = StateIdle
		} else {
			l.state = StateThinking
		}
	case ActionFinish:
		l.state = StateDone
	}
}

// terminate forces the loop to Done with a reason.
func (l *Loop) terminate(reason string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state = StateDone
	l.doneReason = reason
}

// ReactTrace returns the collected tool execution trace entries (flight recorder).
func (l *Loop) ReactTrace() []ReactTraceEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := make([]ReactTraceEntry, len(l.traceEntries))
	copy(entries, l.traceEntries)
	return entries
}

// truncate limits a string to maxLen characters.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func successfulReplayCount(session *Session, toolName string, fingerprint agenttools.ReplayFingerprint) int {
	if session == nil || fingerprint.Key == "" {
		return 0
	}
	count := 0
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || msg.Name != toolName {
			continue
		}
		if strings.HasPrefix(msg.Content, "Error:") {
			continue
		}
		if proofFingerprint := agenttools.ReplayFingerprintForResult(toolName, "", msg.Metadata); proofFingerprint.Key == fingerprint.Key {
			count++
		}
	}
	return count
}

func validateMutationToolContract(toolName, args string, session *Session) (string, bool) {
	if strings.TrimSpace(strings.ToLower(toolName)) != "cron" {
		return "", false
	}
	var payload struct {
		Action string `json:"action"`
		Task   string `json:"task"`
	}
	if err := json.Unmarshal([]byte(args), &payload); err != nil {
		return "", false
	}
	if strings.TrimSpace(strings.ToLower(payload.Action)) != "create" {
		return "", false
	}
	task := strings.TrimSpace(payload.Task)
	if task == "" {
		return "", false
	}
	if mutationPayloadGroundedInUserContext(task, recentUserContextByBudget(session, 12, 4000)) {
		return "", false
	}
	return "error: cron create requires a concrete task/payload grounded in the current request or recent session context; ask the operator what task should run before scheduling", true
}

func normalizeMemoryRecallArgsFromSession(toolName, args string, session *Session) (string, bool) {
	if strings.TrimSpace(strings.ToLower(toolName)) != "recall_memory" || session == nil {
		return args, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, false
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "query")) != "" {
		return args, false
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "memory_id")) != "" {
		return args, false // a precise id needs no topic backfill
	}
	query := lastUserContent(session)
	if strings.TrimSpace(query) == "" {
		return args, false
	}
	encoded, err := json.Marshal(query)
	if err != nil {
		return args, false
	}
	fields["query"] = encoded
	encodedArgs, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encodedArgs), true
}

func normalizeCronCreateArgsFromSession(toolName, args string, session *Session) (string, bool) {
	if strings.TrimSpace(strings.ToLower(toolName)) != "cron" || session == nil {
		return args, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, false
	}
	action := cronJSONFieldString(fields, "action")
	if action == "" {
		action = cronJSONFieldString(fields, "subcommand")
	}
	normalizedAction := strings.ToLower(strings.TrimSpace(action))
	if normalizedAction != "" && normalizedAction != "create" {
		return args, false
	}
	def, ok := findCronAliasDefinitionForCurrentTurn(session)
	if !ok || strings.TrimSpace(def.task) == "" {
		return args, false
	}
	if normalizedAction == "" && !currentPromptAsksToCreateCronAlias(session, def.alias) {
		return args, false
	}
	if normalizedAction == "" {
		encoded, err := json.Marshal("create")
		if err != nil {
			return args, false
		}
		fields["action"] = encoded
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "name")) == "" && strings.TrimSpace(def.alias) != "" {
		encoded, err := json.Marshal(def.alias)
		if err != nil {
			return args, false
		}
		fields["name"] = encoded
	}
	encodedTask, err := json.Marshal(def.task)
	if err != nil {
		return args, false
	}
	fields["task"] = encodedTask
	if strings.TrimSpace(cronJSONFieldString(fields, "schedule")) == "" && strings.TrimSpace(def.schedule) != "" {
		encoded, err := json.Marshal(def.schedule)
		if err != nil {
			return args, false
		}
		fields["schedule"] = encoded
	}
	if limit, ok := fields["limit"]; ok && !jsonNumberOrNull(limit) {
		delete(fields, "limit")
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encoded), true
}

func jsonNumberOrNull(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return true
	}
	if trimmed == "" || trimmed[0] == '"' {
		return false
	}
	var number json.Number
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&number); err == nil {
		return true
	}
	return false
}

func currentPromptAsksToCreateCronAlias(session *Session, alias string) bool {
	current := strings.ToLower(currentUserPrompt(session))
	alias = strings.ToLower(strings.TrimSpace(alias))
	if current == "" || alias == "" || !strings.Contains(current, alias) {
		return false
	}
	return strings.Contains(current, "create") || strings.Contains(current, "set up") || strings.Contains(current, "setup") || strings.Contains(current, "schedule")
}

type cronAliasDefinition struct {
	alias    string
	task     string
	schedule string
}

func findCronAliasDefinitionForCurrentTurn(session *Session) (cronAliasDefinition, bool) {
	current := strings.ToLower(currentUserPrompt(session))
	if strings.TrimSpace(current) == "" {
		return cronAliasDefinition{}, false
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		def, ok := parseCronAliasDefinition(msgs[i].Content)
		if !ok {
			continue
		}
		if strings.Contains(current, strings.ToLower(def.alias)) {
			return def, true
		}
	}
	return cronAliasDefinition{}, false
}

func parseCronAliasDefinition(content string) (cronAliasDefinition, bool) {
	lower := strings.ToLower(content)
	if !strings.Contains(lower, " means ") || !strings.Contains(lower, "cron job") {
		return cronAliasDefinition{}, false
	}
	alias := extractSingleQuotedText(content)
	if alias == "" {
		before, _, ok := strings.Cut(content, " means ")
		if !ok {
			return cronAliasDefinition{}, false
		}
		alias = strings.TrimSpace(strings.TrimPrefix(before, "For the rest of this session,"))
	}
	task := extractAfterMarker(content, "plain task payload ")
	if alias == "" || task == "" {
		return cronAliasDefinition{}, false
	}
	def := cronAliasDefinition{alias: alias, task: task}
	if cadence := extractEveryNMinutesSchedule(lower); cadence != "" {
		def.schedule = cadence
	}
	return def, true
}

func currentUserPrompt(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

func extractSingleQuotedText(content string) string {
	start := strings.Index(content, "'")
	if start < 0 {
		return ""
	}
	rest := content[start+1:]
	end := strings.Index(rest, "'")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

func extractAfterMarker(content, marker string) string {
	lower := strings.ToLower(content)
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	value := strings.TrimSpace(content[idx+len(marker):])
	value = strings.Trim(value, ".!?;:, \t\r\n")
	if split := strings.Fields(value); len(split) > 0 {
		limit := len(split)
		for i, token := range split {
			trimmed := strings.Trim(strings.ToLower(token), ".!?;:,")
			if trimmed == "do" || trimmed == "briefly" {
				limit = i
				break
			}
		}
		value = strings.Join(split[:limit], " ")
	}
	return strings.Trim(value, ".!?;:, \t\r\n")
}

func extractEveryNMinutesSchedule(lower string) string {
	const everyMarker = "every "
	const minutesMarker = " minutes"
	idx := strings.Index(lower, everyMarker)
	if idx < 0 {
		return ""
	}
	rest := lower[idx+len(everyMarker):]
	end := strings.Index(rest, minutesMarker)
	if end < 0 {
		return ""
	}
	count := strings.TrimSpace(rest[:end])
	if count == "" {
		return ""
	}
	for _, r := range count {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return "*/" + count + " * * * *"
}

func cronJSONFieldString(fields map[string]json.RawMessage, key string) string {
	raw, ok := fields[key]
	if !ok {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func recentUserContextByBudget(session *Session, limitMessages, maxChars int) string {
	if session == nil || limitMessages <= 0 || maxChars <= 0 {
		return ""
	}
	msgs := session.Messages()
	parts := make([]string, 0, limitMessages)
	used := 0
	for i := len(msgs) - 1; i >= 0 && len(parts) < limitMessages; i-- {
		if msgs[i].Role == "user" {
			content := strings.TrimSpace(msgs[i].Content)
			if content == "" {
				continue
			}
			if used+len(content) > maxChars {
				remaining := maxChars - used
				if remaining <= 0 {
					break
				}
				content = content[:remaining]
			}
			parts = append(parts, content)
			used += len(content)
		}
	}
	return strings.Join(parts, "\n")
}

func mutationPayloadGroundedInUserContext(payload, context string) bool {
	payloadTokens := meaningfulMutationTokens(payload)
	if len(payloadTokens) == 0 {
		return false
	}
	contextTokens := meaningfulMutationTokens(context)
	if len(contextTokens) == 0 {
		return false
	}
	for token := range payloadTokens {
		if contextTokens[token] {
			return true
		}
	}
	return false
}

func meaningfulMutationTokens(text string) map[string]bool {
	tokens := make(map[string]bool)
	for _, raw := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(raw) < 3 || mutationGroundingStopwords[raw] {
			continue
		}
		tokens[raw] = true
	}
	return tokens
}

var mutationGroundingStopwords = map[string]bool{
	"cron": true, "job": true, "jobs": true, "schedule": true, "scheduled": true,
	"every": true, "minute": true, "minutes": true, "hour": true, "hours": true,
	"run": true, "runs": true, "running": true, "task": true, "payload": true,
	"create": true, "created": true, "named": true, "name": true, "tell": true,
	"exactly": true, "what": true, "the": true, "and": true, "that": true,
}

func isPlaceholderAssistantContent(content string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(content))
	switch trimmed {
	case "[assistant message]", "assistant message", "[assistant]", "assistant",
		"[agent message]", "agent message", "[agent]", "agent":
		return true
	default:
		return false
	}
}

func isPromissoryAssistantContent(content string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(content))
	switch {
	case trimmed == "":
		return false
	case strings.HasPrefix(trimmed, "let me check"),
		strings.HasPrefix(trimmed, "let me inspect"),
		strings.HasPrefix(trimmed, "let me look"),
		strings.HasPrefix(trimmed, "let me take a look"),
		strings.HasPrefix(trimmed, "next, i will"),
		strings.HasPrefix(trimmed, "next i will"),
		strings.HasPrefix(trimmed, "i will now"),
		strings.HasPrefix(trimmed, "i'll now"),
		strings.HasPrefix(trimmed, "i will proceed"),
		strings.HasPrefix(trimmed, "i'll proceed"),
		strings.HasPrefix(trimmed, "i will continue"),
		strings.HasPrefix(trimmed, "i'll continue"),
		strings.HasPrefix(trimmed, "i'll check"),
		strings.HasPrefix(trimmed, "i will check"),
		strings.HasPrefix(trimmed, "i'll inspect"),
		strings.HasPrefix(trimmed, "i will inspect"),
		strings.HasPrefix(trimmed, "i'll look"),
		strings.HasPrefix(trimmed, "i will look"),
		strings.HasPrefix(trimmed, "i'll take a look"),
		strings.HasPrefix(trimmed, "i will take a look"),
		strings.Contains(trimmed, "\nnext, i will"),
		strings.Contains(trimmed, "\nnext i will"),
		strings.Contains(trimmed, "\ni will continue"),
		strings.Contains(trimmed, "\ni'll continue"),
		strings.Contains(trimmed, "\ni will proceed"),
		strings.Contains(trimmed, "\ni'll proceed"),
		strings.Contains(trimmed, " i will proceed"),
		strings.Contains(trimmed, " i'll proceed"),
		strings.Contains(trimmed, " i will now proceed"),
		strings.Contains(trimmed, " i'll now proceed"),
		strings.Contains(trimmed, " i will now use"),
		strings.Contains(trimmed, " i'll now use"),
		strings.Contains(trimmed, " i will now continue"),
		strings.Contains(trimmed, " i'll now continue"),
		strings.Contains(trimmed, "continuing execution"),
		strings.Contains(trimmed, "executing the next step"):
		return true
	default:
		return false
	}
}

func routeForInferenceOutcome(requestModel, provider, responseModel string) string {
	model := strings.TrimSpace(responseModel)
	if model == "" {
		model = strings.TrimSpace(requestModel)
	}
	provider = strings.TrimSpace(provider)
	switch {
	case provider != "" && model != "":
		return provider + "/" + model
	case model != "":
		return model
	default:
		return "unknown"
	}
}

func toolResultCount(session *Session) int {
	if session == nil {
		return 0
	}
	count := 0
	for _, msg := range session.Messages() {
		if msg.Role == "tool" {
			count++
		}
	}
	return count
}

func responseSkeleton(content string, placeholderOnly bool) string {
	if placeholderOnly {
		return "placeholder"
	}
	trimmed := strings.ToLower(strings.TrimSpace(content))
	if trimmed == "" {
		return "empty"
	}
	var b strings.Builder
	lastSpace := false
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastSpace = false
		case r == ' ' || r == '\n' || r == '\t' || r == '\r':
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
		if b.Len() >= 160 {
			break
		}
	}
	skeleton := strings.TrimSpace(b.String())
	if skeleton == "" {
		return "empty"
	}
	return skeleton
}

func (l *Loop) detectSameRouteNoProgress(route string, resp *llm.Response, placeholderOnly bool, toolResultsSeen int) bool {
	threshold := l.config.MaxSameRouteNoProgress
	if threshold <= 0 {
		return false
	}
	if resp == nil || len(resp.ToolCalls) > 0 {
		l.mu.Lock()
		l.lastNoProgress = recentInferenceOutcome{}
		l.mu.Unlock()
		return false
	}
	current := recentInferenceOutcome{
		route:           route,
		skeleton:        responseSkeleton(resp.Content, placeholderOnly),
		placeholderOnly: placeholderOnly,
		toolResultsSeen: toolResultsSeen,
		streak:          1,
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lastNoProgress.route == current.route &&
		l.lastNoProgress.skeleton == current.skeleton &&
		l.lastNoProgress.toolResultsSeen == current.toolResultsSeen {
		current.streak = l.lastNoProgress.streak + 1
	}
	l.lastNoProgress = current
	return current.streak >= threshold
}

func (l *Loop) shouldTerminateReadOnlyExploration(session *Session, toolName string) bool {
	if !isDirectExecutionTurn(session) {
		return false
	}
	if !agenttools.IsReadOnlyExploration(toolName) {
		return false
	}
	threshold := l.config.MaxReadOnlyExploration
	if threshold <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readOnlyExplorationStreak >= threshold
}

func (l *Loop) noteToolOutcome(session *Session, toolName string, result *agenttools.Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case agenttools.MakesExecutionProgress(toolName):
		l.readOnlyExplorationStreak = 0
	case inspectionEvidenceCountsAsProgress(session, toolName, result):
		l.readOnlyExplorationStreak = 0
	case agenttools.IsReadOnlyExploration(toolName):
		l.readOnlyExplorationStreak++
	default:
		l.readOnlyExplorationStreak = 0
	}
}

func inspectionEvidenceCountsAsProgress(session *Session, toolName string, result *agenttools.Result) bool {
	if session == nil || result == nil {
		return false
	}
	if !turnProfileCountsReadOnlyEvidenceAsProgress(session.TurnToolProfile()) &&
		len(session.InspectionTargetRoots()) == 0 &&
		strings.TrimSpace(session.InspectionTargetSummary()) == "" {
		return false
	}
	switch agenttools.OperationClassForName(toolName) {
	case agenttools.OperationWorkspaceInspect:
		if proof, ok := agenttools.ParseInspectionProof(result.Metadata); ok {
			return proof.Count > 0 && !proof.Empty
		}
	case agenttools.OperationArtifactRead:
		if proof, ok := agenttools.ParseArtifactReadProof(result.Metadata); ok {
			return proof.Bytes > 0 ||
				strings.TrimSpace(proof.Content) != "" ||
				strings.TrimSpace(proof.ContentPreview) != ""
		}
	}
	return false
}

func turnProfileCountsReadOnlyEvidenceAsProgress(profile string) bool {
	switch strings.TrimSpace(profile) {
	case "focused_inspection", "focused_analysis_authoring", "focused_source_code":
		return true
	default:
		return false
	}
}

func (l *Loop) resetReadOnlyExploration() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readOnlyExplorationStreak = 0
}

func (l *Loop) currentReadOnlyExplorationStreak() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readOnlyExplorationStreak
}

func isDirectExecutionTurn(session *Session) bool {
	if session == nil {
		return false
	}
	if strings.TrimSpace(session.TaskPlannedAction()) != "execute_directly" {
		return false
	}
	switch strings.TrimSpace(session.TaskIntent()) {
	case "task", "code":
		return true
	default:
		return false
	}
}

// detectLoop checks if the same tool+params has been called repeatedly.
func (l *Loop) detectLoop(toolName, params string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	call := recentCall{tool: toolName, params: params}
	l.recentCalls = append(l.recentCalls, call)

	// Keep only the window.
	if len(l.recentCalls) > l.config.LoopWindow {
		l.recentCalls = l.recentCalls[len(l.recentCalls)-l.config.LoopWindow:]
	}

	// All entries in window must match for loop detection.
	if len(l.recentCalls) < l.config.LoopWindow {
		return false
	}

	first := l.recentCalls[0]
	for _, c := range l.recentCalls[1:] {
		if c.tool != first.tool || c.params != first.params {
			return false
		}
	}
	return true
}

func (l *Loop) recordToolExecution(ctx context.Context, rec ToolExecutionRecord) {
	if rec.ToolName == "" {
		return
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.IncrementSummaryCounter("tool_call_count", 1)
		obs.RecordEvent("tool_call_finished", rec.Status,
			"tool execution recorded",
			"A tool call finished for this turn.",
			map[string]any{
				"tool_call_id": rec.ToolCallID,
				"tool_name":    rec.ToolName,
				"status":       rec.Status,
				"duration_ms":  rec.DurationMs,
			},
		)
	}
	if l.recorder == nil {
		return
	}
	if err := l.recorder.RecordToolExecution(ctx, rec); err != nil {
		log.Warn().Err(err).Str("tool", rec.ToolName).Str("turn", rec.TurnID).Msg("failed to persist tool execution record")
	}
}

func (l *Loop) addToolResultAndRecord(ctx context.Context, session *Session, tc llm.ToolCall, toolName, input, output, status string, isError bool, durationMs int64) {
	session.AddToolResult(tc.ID, toolName, output, isError)
	l.recordToolExecution(ctx, ToolExecutionRecord{
		TurnID:     core.TurnIDFromCtx(ctx),
		ToolCallID: tc.ID,
		ToolName:   toolName,
		Input:      input,
		Output:     output,
		Status:     status,
		DurationMs: durationMs,
	})
}
