package agent

import (
	"context"
	"errors"
	"fmt"
	"kopos/internal/core"
	"kopos/internal/textutil"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/littlelamb"
	"kopos/internal/agent/policy"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/db"
	"kopos/internal/llm"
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
	StateSuspended                   // Terminal for THIS run: turn yielded awaiting async approval; a reconciler resumes it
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
	case StateSuspended:
		return "suspended"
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

// LoopConfig controls the ReAct loop behavior.
type LoopConfig struct {
	MaxTurns int // Maximum thinking iterations before forced stop
	// ToolResultContextTokens bounds what one tool result may inject into context (0 = auto,
	// negative disables). agent.tool_result_context_tokens.
	ToolResultContextTokens int
	// ParallelToolWorkers bounds concurrent parallel-safe tool calls per response (0 = auto,
	// negative disables). agent.parallel_tool_workers.
	ParallelToolWorkers    int
	IdleThreshold          int           // Consecutive NoOps before entering Idle state
	LoopWindow             int           // Sliding window size for loop detection
	MaxSameRouteNoProgress int           // Same-route repeated no-progress completions before termination
	MaxReadOnlyExploration int           // Successful read-only exploration steps on execute_directly turns before termination
	ReadOnlyHardCap        int           // Total read-only tool calls per turn before hard suppression (0 = auto 3*MaxReadOnlyExploration, <0 = disabled)
	MaxLoopDuration        time.Duration // Wall-clock deadline for entire ReAct loop
	// ThreatCautionCeiling is the authority a turn is capped at once injection is detected. The
	// pipeline applies it to hostile INBOUND text; the loop applies the same ceiling when hostile
	// text arrives mid-turn in TOOL OUTPUT, so a page the agent reads cannot be safer than the
	// same content pasted into the request. Zero value (External) is the fail-closed default.
	ThreatCautionCeiling core.AuthorityLevel
	// ReceiptRetentionMaxCount bounds actuation-receipt retention, passed into each turn's ToolContext
	// (0 = default, negative = keep all). Sourced from BrowserConfig so the audit-evidence window is
	// operator-configured rather than a hardcoded ~4-day default.
	ReceiptRetentionMaxCount int
	// BrowserActuation is the effective browser posture, passed into each turn's ToolContext so the
	// agent can see whether actuation really executes before it plans around it.
	BrowserActuation string
	// BashUnconfined and BashExtraWritableRoots are passed into each turn's ToolContext; see
	// tools.Context. The zero value is the confined default.
	BashUnconfined         bool
	BashExtraWritableRoots []string
	// BashEnvPassthrough and ProtectedPaths are sandbox.env_passthrough and Config.ProtectedPaths,
	// passed into each turn's ToolContext (KOP-313).
	BashEnvPassthrough []string
	ProtectedPaths     []string
	// UntrustedTaintOff turns off the turn-taint gate (security.untrusted_taint = false). The
	// zero value keeps the gate on, so a loop built without this field set (a subagent, a test
	// harness) fails closed (KOP-311).
	UntrustedTaintOff bool
	// DisableMemoryIngest prevents Loop.persist from writing turn memories into
	// durable storage when PostTurnIngest is false (e.g. benchmark turns, #325).
	DisableMemoryIngest bool
	// TurnBackupRoot overrides the base directory for per-request file backups
	// (defaults to tools.DefaultTurnBackupRoot() in the kopos data directory, #359).
	TurnBackupRoot string

	// BoundarySecret is the HMAC key for output trust-boundary verification. It
	// MUST match the key used to tag the system prompt; a nil/empty key makes
	// boundary tags forgeable, defeating injection-boundary detection.
	BoundarySecret []byte
	LongTurn       LongTurnPolicy
	MemoryBudgets  map[string]float64
}

// DefaultLoopConfig returns sensible defaults.
func DefaultLoopConfig() LoopConfig {
	return LoopConfig{
		MaxTurns:               core.DefaultMaxReactTurns, // single source; operator override is agent.autonomy_max_react_turns
		MaxLoopDuration:        300 * time.Second,         // 5 min — local models need 60-80s per call
		IdleThreshold:          3,
		LoopWindow:             3,
		MaxSameRouteNoProgress: 2,
		MaxReadOnlyExploration: core.DefaultMaxReadOnlyExploration,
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
	for _, message := range slices.Backward(messages) {
		if message.Role == role {
			content := message.Content
			if len(content) > maxLen {
				return textutil.TruncateBytes(content, maxLen) + "…"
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
	avoidedRoutes             map[string]bool // per-turn: "provider/model" routes excluded after a no-progress churn so the next inference advances to a fallback (F-A5)
	readOnlyExplorationStreak int
	totalReadOnlyCalls        int             // per-turn cumulative read-only calls across all profiles (#261)
	recalledEvidenceIDs       map[string]bool // tool_call_ids already recalled via recall_memory in this turn
	unchangedReadOnlyStreak   int
	unchangedReadOnlyByTool   map[string]int             // per-tool unchanged read-only result streak (#210)
	seenReadOnlyArgs          map[string]map[string]bool // tool -> canonical args seen in this turn (#243)
	hydratedTools             map[string]bool            // tools loaded via request_tools in this turn (#259)
	ranTools                  map[string]bool            // tools that have executed at least once in this turn (#259)
	readOnlyExplorationStops  int               // per-turn: times the churn guard stopped read-only exploration (1: not run, 2: reflect, 3: end)
	lengthRetries             int               // per-turn count of finish_reason=length answerless-overrun continuations (bounded by maxLengthTruncationRetries)
	truncatedToolRetries      int               // per-turn count of finish_reason=length truncated tool-call recoveries (#221)
	compactNextThink          bool              // set after finish_reason=length so the retry compacts before sending (KOP-498)
	lastTruncatedPromptTok    int               // estimated tokens of the request that hit finish_reason=length
	finalReplyRequested       bool              // per-turn: the tools-off final-reply call ran (at most once; loop_final_reply.go)
	finalReplyErr             error             // per-turn: provider/transport error from requestFinalReply so Run does not mask it as empty_model_response (#449)
	promiseContinuationUsed   bool              // per-turn: one continuation after a promise-only reply with no artifact write (#265)
	failedCalls               map[string]int    // tool+params → failure count (error dedup)
	consecutiveToolErrors     map[string]int    // tool → consecutive errors regardless of args (#255)
	successfulCalls           map[string]int    // protected resource/effect fingerprint → prior successes in this turn
	seenToolResults           map[string]int    // tool+result hash → times returned in this turn (KOP-399 unchanged-result notice)
	traceEntries              []ReactTraceEntry // flight recorder
	turnFileBackups           *agenttools.TurnFileBackupLedger
	doneReason                string
	promptInventoryRecorded   bool          // one-shot guard: the STABLE system-prompt-prefix inventory is recorded once (byte-stable across ReAct iterations)
	dynamicTailHash           string        // last-recorded hash of the DYNAMIC grounding tail; it varies per turn, so its inventory is re-recorded whenever the hash changes
	refusals                  []turnRefusal // this turn's calls the approval gate or a path-ending policy denial refused (see loop_approval_refusal.go)
	prevPromptDigests         [][32]byte    // wire-form digest of each message of the previous model call in this turn (KOP-398 prefix check)
	prevPromptHeads           []string      // first prefixCheckHeadBytes of each message of the previous model call (names what a rewrite changed)
	prevPromptTailFrom        int           // index where the previous call's trailing overlay notes start (a swap from there on is tail_only)

	// scopeCache holds this turn's resolved per-subagent tool allow-list (KOP-325); see subagent_tool_scope.go.
	scopeCache subagentScopeCache

	// Dependencies injected at construction.
	llm            llm.Completer
	tools          *ToolRegistry
	recorder       ToolCallRecorder
	policy         *policy.Engine
	approvals      *policy.ApprovalManager
	informer       UserInformer
	overflowParker OverflowParker
	injection      *InjectionDetector
	memory         TurnIngestor
	context        *ContextBuilder
	normalizer     *agenttools.NormalizationFactory
	store          *db.Store
	// littleLamb is the optional constrained-call BACKSTOP. nil = disabled (no
	// behavior change). When non-nil and a think turn produces no tool call after
	// native + text-fallback, it grammar-forces one via the bundled sidecar.
	littleLamb *littlelamb.ConstrainedCaller
	// fetchAsset downloads a remote binary asset (image/media) for the fetch_asset
	// tool; nil = fetch_asset degrades gracefully.
	fetchAsset func(ctx context.Context, url string, maxBytes int64) (*agenttools.FetchedAsset, error)
	// embedder ranks the tool catalog for get_tool_list and request_tools
	// suggestions. nil makes both return the full catalog.
	embedder *llm.EmbeddingClient
	// browser is the shared managed browser injected into each turn's ToolContext,
	// backing the native browser_* web-actuation tools. nil disables those tools
	// gracefully (a clear message, not an error).
	browser agenttools.BrowserActuator
	// identity is the resolve-only, identity.*-scoped keystore view backing browser_type's
	// identity_ref injection. nil disables identity_ref gracefully.
	identity agenttools.IdentityResolver
	// subagentRunner executes roster subagents in isolated child loops (KOP-314).
	subagentRunner agenttools.SubagentRunner
	// delegationDepth tracks nesting depth (0 = root/parent, 1 = child subagent).
	delegationDepth int
	// suspended is set (async approval mode only) when a gated tool call yielded the turn
	// awaiting operator approval. Non-nil makes Run terminate with ErrTurnSuspended; a
	// reconciler later re-runs the turn, which resumes from the persisted session.
	// See loop_suspend.go for the suspend/resume mechanism.
	suspended *suspendInfo
	// compactedToolCalls tracks tool_call_id -> tool_name for tool results sent
	// to the model as compacted stubs during this loop, so a subsequent
	// recall_memory(tool_call_id=...) emits a context_eviction_regret signal (KOP-179).
	compactedToolCalls map[string]string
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
	Memory      TurnIngestor
	Context     *ContextBuilder
	Normalizers *agenttools.NormalizationFactory
	Store       *db.Store
	// LittleLamb is the optional constrained-call backstop. nil leaves the loop
	// behavior unchanged.
	LittleLamb *littlelamb.ConstrainedCaller
	// FetchAsset downloads a remote binary asset via the SSRF-safe channel
	// MediaService; wires the fetch_asset tool. nil leaves fetch_asset a graceful no-op.
	FetchAsset func(ctx context.Context, url string, maxBytes int64) (*agenttools.FetchedAsset, error)
	// Embedder ranks the tool catalog by meaning for get_tool_list and the
	// request_tools suggestions. nil makes both return the full catalog.
	Embedder *llm.EmbeddingClient
	// Browser is the shared managed browser backing the native browser_* tools;
	// nil disables them gracefully.
	Browser agenttools.BrowserActuator
	// Identity is the resolve-only, identity.*-scoped keystore view backing browser_type's
	// identity_ref injection; nil disables identity_ref gracefully.
	Identity agenttools.IdentityResolver
	// Informer delivers a proactive in-flight message to the user. It backs the turn-ceiling
	// continuation ask; nil marks the run unattended, so the ceiling is enforced without asking.
	Informer UserInformer
	// OverflowParker stores the part of an oversized tool result that will not fit the per-result
	// context budget. nil still bounds the result, but the notice says the remainder is
	// unavailable rather than pointing at a retrieval path that does not exist.
	OverflowParker OverflowParker
	// SubagentRunner executes roster subagents in isolated child loops (KOP-314).
	SubagentRunner agenttools.SubagentRunner
	// DelegationDepth tracks nesting depth (0 = parent, 1 = child subagent).
	DelegationDepth int
}

type ToolExecutionRecord struct {
	TurnID               string
	ToolCallID           string
	ToolName             string
	Input                string
	Output               string
	Status               string
	DurationMs           int64
	ErrorStreak          int
	ExplorationStreak    int
	StreakGuardExemption string
	RecalledMemories     []agenttools.RecalledMemoryOrigin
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
		informer:        deps.Informer,
		overflowParker:  deps.OverflowParker,
		injection:       deps.Injection,
		memory:          deps.Memory,
		context:         deps.Context,
		normalizer:      deps.Normalizers,
		store:           deps.Store,
		littleLamb:      deps.LittleLamb,
		fetchAsset:      deps.FetchAsset,
		embedder:        deps.Embedder,
		browser:         deps.Browser,
		identity:        deps.Identity,
		subagentRunner:  deps.SubagentRunner,
		delegationDepth: deps.DelegationDepth,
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
	// Install this run's spend-decision channel for every inference it makes. It goes on the
	// context rather than the Service because the Service is process-wide and outlives the run,
	// while "who can be asked" is a property of the run.
	ctx = llm.WithSpendAuthorizer(ctx, &spendCeilingAuthorizer{loop: l, session: session})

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
	ctx, dl := l.newLoopDeadline(ctx, loopDuration)
	l.mu.Lock()
	l.lengthRetries = 0        // per-turn: length-overrun continuations are bounded within a single Run
	l.truncatedToolRetries = 0 // per-turn: truncated tool-call recoveries are bounded within a single Run
	l.readOnlyExplorationStops = 0
	l.finalReplyRequested = false
	l.finalReplyErr = nil
	l.promiseContinuationUsed = false
	l.avoidedRoutes = nil // per-turn: churn-avoided routes get a fresh chance next turn (transient issues resolve)
	// Resume entry: when the resume driver has seeded a previously-yielded tool call onto the
	// session, start in StateActing so we dispatch it directly from the message history instead
	// of re-calling the LLM (which could emit a different call).
	//
	// This used to be gated on the synchronous/async toggle. Yield-resume is now the only
	// approval model, so the gate is gone with it. The hazard the gate described remains and is
	// unchanged in kind: a leftover unresolved pending call (e.g. one dropped by loop detection)
	// re-entering the same in-memory session replays the stale call and skips inference. A fresh
	// turn has no pending calls. (3b replaces this pendingCalls inference with an explicit
	// reconciler-set resume marker.)
	if l.approvals != nil && len(session.PendingToolCalls()) > 0 {
		l.state = StateActing
	}
	l.mu.Unlock()
	log.Debug().Str("session", session.ID).Int("max_turns", l.config.MaxTurns).Msg("ReAct loop started")

	for {
		l.mu.Lock()
		if l.state == StateDone {
			l.mu.Unlock()
			final := l.finalizeContent(ctx, session)
			l.recordTerminalSelection(ctx, session, final, "state_done.finalizeContent")
			if strings.TrimSpace(final) == "" {
				if err := l.finalReplyError(); err != nil {
					return "", err
				}
			}
			return final, nil
		}
		if l.suspended != nil {
			l.state = StateSuspended
			l.mu.Unlock()
			return l.finalizeSuspend(ctx, session)
		}
		state := l.state
		l.mu.Unlock()

		if expired, limit := dl.check(ctx); expired {
			return l.finalizeOnDeadline(ctx, session, limit)
		}

		select {
		case <-ctx.Done():
			l.terminate("context cancelled")
			return "", ctx.Err()
		default:
		}

		switch state {
		case StateThinking:
			content, err, terminal := l.stepThinking(ctx, session)
			if terminal {
				return content, err
			}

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
			l.stepPersisting(ctx, session)

		case StateReflecting:
			action, err := l.reflect(ctx, session)
			if err != nil {
				if errors.Is(err, ErrMaxTurns) {
					l.terminate("max turns exceeded")
					content := l.finalizeContent(ctx, session)
					l.recordTerminalSelection(ctx, session, content, "max_turns.finalizeContent")
					return content, err
				}
				l.terminate(fmt.Sprintf("reflection error: %v", err))
				return "", err
			}
			l.transition(action)

		case StateIdle:
			l.terminate("idle: no progress")
			final := l.finalizeContent(ctx, session)
			l.recordTerminalSelection(ctx, session, final, "idle.finalizeContent")
			return final, nil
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

// instructionReminderText is layered as a trailing system overlay on long turns
// (turnCount >= 8, every 4 iterations) to prevent system prompt instruction fade
// without mutating session.Messages or invalidating the KV-cache prefix.
const instructionReminderText = "[Instruction reminder: Stay focused on the user's request. " +
	"Use tools when needed. Be concise and direct. " +
	"If a task is complete, say so clearly.]"

	// think calls the LLM and interprets the response.
