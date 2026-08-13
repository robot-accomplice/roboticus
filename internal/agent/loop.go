package agent

import (
	"context"
	"errors"
	"fmt"
	"roboticus/internal/core"
	"roboticus/internal/textutil"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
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

const (
	reflectContinuePrefix = "CONTINUE_EXECUTION"
)

const reflectInstruction = "Post-observation reflection mode: tools are disabled. The full conversation above (the user's task and every tool result) is your source of truth; the brief overlay below lists only any open issues and your finalization instruction. Write the final answer to the user's task now, directly and in your own words, using the tool results and observations in the conversation above as your facts. Give only the answer itself: do not restate the task, do not mention these instructions, and do not say whether the results are sufficient or whether further action is needed. Only if more execution is strictly required, instead make the first line CONTINUE_EXECUTION and then briefly explain what remains to be done."
const continuationInstruction = "Post-observation continuation mode: you are resuming execution. The conversation above (including every prior tool result) is your source of truth; the brief overlay below lists only the open issues and the explicit remaining work. Use the tool results in the conversation above plus that remaining-work summary to decide the next bounded execution step. Continue execution only as far as needed to close the named remaining work, then return to observation/reflection."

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
		Msg("scrubbing CONTINUE_EXECUTION sentinel from user-visible assistant content; the control-token detector should have caught this earlier; investigate the upstream call path")
	return strings.TrimSpace(content[:start])
}

// LoopConfig controls the ReAct loop behavior.
type LoopConfig struct {
	MaxTurns int // Maximum thinking iterations before forced stop
	// MaxTurnContinuations bounds how many times the operator may extend this run past MaxTurns.
	// 0 = auto (core.DefaultMaxTurnContinuations). Only the operator can spend it; the agent has
	// no path to extend its own budget.
	MaxTurnContinuations int
	// ToolResultContextBytes bounds what one tool result may inject into context (0 = auto,
	// negative disables). agent.tool_result_context_bytes.
	ToolResultContextBytes int
	IdleThreshold          int           // Consecutive NoOps before entering Idle state
	LoopWindow             int           // Sliding window size for loop detection
	MaxSameRouteNoProgress int           // Same-route repeated no-progress completions before termination
	MaxReadOnlyExploration int           // Successful read-only exploration steps on execute_directly turns before termination
	MaxLoopDuration        time.Duration // Wall-clock deadline for entire ReAct loop
	// JudgeIndependentlyRouted states whether the answer judge runs on a route of its OWN
	// (agent.grounding_judge_model is pinned). When it is false the judge takes the router's
	// default -- the same route that produced the draft -- so the model marks its own work and its
	// rejection is not an independent check. See rememberRejectedDraft.
	//
	// The zero value is the SAFE direction for answer fidelity here: an unstated route is assumed
	// non-independent, so a rejected draft is retained as a candidate rather than destroyed on an
	// unverified verdict. It does not weaken any other gate; the draft still only ships when there
	// is nothing whatever to replace it with.
	JudgeIndependentlyRouted bool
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

	// BoundarySecret is the HMAC key for output trust-boundary verification. It
	// MUST match the key used to tag the system prompt; a nil/empty key makes
	// boundary tags forgeable, defeating injection-boundary detection.
	BoundarySecret []byte
}

// DefaultLoopConfig returns sensible defaults.
func DefaultLoopConfig() LoopConfig {
	return LoopConfig{
		MaxTurns:               core.DefaultMaxReactTurns, // single source; operator override is agent.autonomy_max_react_turns
		MaxLoopDuration:        300 * time.Second,         // 5 min — local models need 60-80s per call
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
	grantedTurns              int // extra turns granted by operator continuations (see loop_turn_ceiling.go)
	continuations             int // how many continuations the operator has granted this run
	noOpCount                 int
	recentCalls               []recentCall
	lastNoProgress            recentInferenceOutcome
	avoidedRoutes             map[string]bool // per-turn: "provider/model" routes excluded after a no-progress churn so the next inference advances to a fallback (F-A5)
	readOnlyExplorationStreak int
	lengthRetries             int               // per-turn count of finish_reason=length answerless-overrun continuations (bounded by maxLengthTruncationRetries)
	failedCalls               map[string]int    // tool+params → failure count (error dedup)
	successfulCalls           map[string]int    // protected resource/effect fingerprint → prior successes in this turn
	traceEntries              []ReactTraceEntry // flight recorder
	doneReason                string
	promptInventoryRecorded   bool   // one-shot guard: the STABLE system-prompt-prefix inventory is recorded once (byte-stable across ReAct iterations)
	dynamicTailHash           string // last-recorded hash of the DYNAMIC grounding tail; it varies per turn, so its inventory is re-recorded whenever the hash changes
	rejectedDraft             string // this turn's last QUALITY-rejected draft, kept so a terminal path can still decide (see rememberRejectedDraft)
	selfAdjudicatedRetries    int    // recovery passes spent on a self-adjudicating judge's rejection (see selfAdjudicatedRetryUsed)

	// Dependencies injected at construction.
	llm            llm.Completer
	draftJudge     *memoizingJudge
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
	// browser is the shared managed browser injected into each turn's ToolContext,
	// backing the native browser_* web-actuation tools. nil disables those tools
	// gracefully (a clear message, not an error).
	browser agenttools.BrowserActuator
	// identity is the resolve-only, identity.*-scoped keystore view backing browser_type's
	// identity_ref injection. nil disables identity_ref gracefully.
	identity agenttools.IdentityResolver
	// suspended is set (async approval mode only) when a gated tool call yielded the turn
	// awaiting operator approval. Non-nil makes Run terminate with ErrTurnSuspended; a
	// reconciler later re-runs the turn, which resumes from the persisted session.
	// See loop_suspend.go for the suspend/resume mechanism.
	suspended *suspendInfo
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
	// DraftJudge answers "is this draft a substantive answer to the request, given this turn's
	// evidence" -- the question three phrase-matchers used to approximate by enumerating
	// vocabulary. nil makes an unevidenced draft unsupported (fails closed); see
	// draft_answer_judge.go.
	DraftJudge DraftAnswerJudge
	// FetchAsset downloads a remote binary asset via the SSRF-safe channel
	// MediaService; wires the fetch_asset tool. nil leaves fetch_asset a graceful no-op.
	FetchAsset func(ctx context.Context, url string, maxBytes int64) (*agenttools.FetchedAsset, error)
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
		draftJudge:      newMemoizingJudge(deps.DraftJudge),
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
		browser:         deps.Browser,
		identity:        deps.Identity,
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
	deadline := time.Now().Add(loopDuration)
	l.mu.Lock()
	l.lengthRetries = 0   // per-turn: length-overrun continuations are bounded within a single Run
	l.draftJudge.forget() // per-turn: a verdict about a draft in an earlier turn says nothing about this one
	l.avoidedRoutes = nil // per-turn: churn-avoided routes get a fresh chance next turn (transient issues resolve)
	// Resume entry (async approval only): when the resume driver has seeded a previously-
	// yielded tool call onto the session, start in StateActing so we dispatch it directly from
	// the message history instead of re-calling the LLM (which could emit a different call).
	// Gated on Async(): in the synchronous model (and thus all current prod turns) a leftover
	// unresolved pending call — e.g. one dropped by loop detection — must NOT hijack a
	// guard-retry / delegation / verifier re-run of the same in-memory session into replaying
	// the stale call and skipping inference. A fresh turn has no pending calls anyway.
	// (3b replaces this pendingCalls inference with an explicit reconciler-set resume marker.)
	if l.approvals != nil && l.approvals.Async() && len(session.PendingToolCalls()) > 0 {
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
			return final, nil
		}
		if l.suspended != nil {
			l.state = StateSuspended
			l.mu.Unlock()
			return l.finalizeSuspend(ctx, session)
		}
		state := l.state
		l.mu.Unlock()

		// Wall-clock deadline check (Rust: react_deadline).
		if time.Now().After(deadline) {
			return l.finalizeOnDeadline(ctx, session, loopDuration)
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

// injectInstructionReminder adds a compact directive summary to prevent
// system prompt instruction fade in long conversations (Rust: build_instruction_reminder).
func (l *Loop) injectInstructionReminder(session *Session) {
	reminder := "[Instruction reminder: Stay focused on the user's request. " +
		"Use tools when needed. Be concise and direct. " +
		"If a task is complete, say so clearly.]"
	session.AddSystemMessage(reminder)
}

// think calls the LLM and interprets the response.
