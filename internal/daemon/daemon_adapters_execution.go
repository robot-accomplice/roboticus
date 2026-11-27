// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"fmt"
	"time"

	"kopos/internal/agent"
	"kopos/internal/agent/littlelamb"
	"kopos/internal/agent/memory"
	"kopos/internal/agent/policy"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/browser"
	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/pipeline"
	"kopos/internal/session"
)

// executorAdapter wraps the full agent loop deps → pipeline.ToolExecutor.
//
// v1.0.6: retriever and store were removed. Memory preparation is the
// pipeline's responsibility (Stage 8.5); the executor just reads what
// the pipeline wrote to the session. See buildAgentContext for details.
//
// v1.0.6 Rust-parity (tool_search port): embedClient + toolSearchCfg
// added so buildAgentContext can do query-time tool pruning via
// agenttools.SelectToolDefs instead of bulk-injecting the full
// registry.
type executorAdapter struct {
	llmSvc          *llm.Service
	store           *db.Store
	tools           *agent.ToolRegistry
	policy          *policy.Engine
	approvals       *policy.ApprovalManager
	injection       *agent.InjectionDetector
	memMgr          *memory.Manager
	embedClient     *llm.EmbeddingClient
	toolSearchCfg   agenttools.ToolSearchConfig
	promptConfig    agent.PromptConfig
	budgetCfg       *core.ContextBudgetConfig
	cacheCfg        *core.CacheConfig
	useDigest       bool
	maxTurnDuration time.Duration
	maxReactTurns   int // agent.autonomy_max_react_turns; 0 = auto (core.DefaultMaxReactTurns)
	// toolResultContextBytes bounds what one tool result may inject into context
	// (agent.tool_result_context_bytes; 0 = auto, negative disables).
	toolResultContextBytes int
	// parallelToolWorkers bounds concurrent parallel-safe tool calls per response (agent.parallel_tool_workers).
	parallelToolWorkers int
	// router backs the per-run UserInformer: the loop's channel back to the user for the
	// turn-ceiling continuation ask. nil leaves every run unattended (ceiling enforced, no ask).
	router *channel.Router
	// overflowParker stores oversized tool output so it is retrievable instead of lost.
	overflowParker agent.OverflowParker
	// threatCautionCeiling is the configured authority cap applied when injection is
	// detected. The pipeline caps hostile INBOUND text at it; the loop caps a turn at
	// the same ceiling when hostile text arrives mid-turn in tool output. Sourced from
	// core.ClaimSecurityConfigFromConfig so both paths honour one configured value.
	threatCautionCeiling core.AuthorityLevel
	// receiptRetentionMaxCount bounds actuation-receipt retention (0 = default, negative = keep all).
	// Sourced from BrowserConfig so the audit-evidence window is operator-configured.
	receiptRetentionMaxCount int
	// browserActuation is the effective browser posture string handed to each turn's ToolContext, so
	// the agent can see whether a click will execute or be staged before it plans around it (KOP-154 (#391)).
	browserActuation string
	// bashUnconfined and bashExtraWritableRoots carry sandbox.confine_bash (inverted, so a site that
	// forgets to set it gets the confined default) and sandbox.allowed_paths into each turn's bash.
	bashUnconfined         bool
	bashExtraWritableRoots []string

	toolRecorder agent.ToolCallRecorder
	skillNames   func() []string
	// boundaryKeys carries each session's HMAC trust-boundary key across the per-turn
	// fresh *session.Session so the signed prompt prefix stays byte-stable (KV-cache reuse);
	// SHARED with streamAdapter so both paths of a session sign with the same key.
	boundaryKeys *boundaryKeyRegistry
	// littleLamb is the optional constrained-call backstop, constructed once at
	// build time when the bundled chat host AND the backstop are both enabled.
	// nil leaves the loop behavior unchanged.
	littleLamb *littlelamb.ConstrainedCaller
	// bundledChatCtxSize is the resolved --ctx-size of the bundled chat sidecar
	// (resolveChatTuning). It clamps the context budget when the primary is the
	// bundled chat route, whose dynamic window is absent from the static model
	// table; 0 when not applicable.
	bundledChatCtxSize int
	// browser is the shared managed browser injected into each turn's ToolContext
	// to back the native browser_* web-actuation tools. nil (browser runtime
	// disabled) leaves those tools gracefully unavailable.
	browser *browser.Browser
	// identity is the resolve-only, identity.*-scoped keystore view backing browser_type's
	// identity_ref injection. nil (no unlocked keystore) leaves identity_ref gracefully unavailable.
	identity agenttools.IdentityResolver
}

// plannedModel is the model this turn will actually be routed to, and it is what the context
// window must be sized from. It used to be a.llmSvc.Primary(), which names the CONFIGURED primary
// and says nothing about routing: on turn 3c28a7a0 (2026-08-10) all 73 pipeline attempts went to
// deepseek-v4-flash (65k window) with zero fallbacks, while the budget was built for the bundled
// 3B's 16,384 - so a 10,704-token preamble that should have been 22% of the budget was 87% of it,
// and the turn was left 1,584 tokens for evidence it needed 7,990 for.
//
// Falls back to the configured primary when routing has nothing to say, which is exactly the old
// behaviour, so an unrouted service is budgeted as before rather than at an unknown window.
func plannedModel(ctx context.Context, svc *llm.Service, tools []llm.ToolDef) string {
	if planned := svc.PlannedModel(ctx, tools); planned != "" {
		return planned
	}
	return svc.Primary()
}

// Window-source labels, recorded beside the window itself so an RCA reader can tell a MEASURED
// window from a guessed one without reading the host config. The distinction is not cosmetic: the
// sidecar number is the server's real --ctx-size, while the table number is a substring guess off
// the model name that was wrong on both production hosts for three days (see
// llm.Service.RouteServedByLocalChatHost).
const (
	windowSourceSidecar = "sidecar" // the local chat host's resolved --ctx-size
	windowSourceTable   = "table"   // llm.ContextWindowForModel, a static name->window guess
	windowSourceUnknown = "unknown" // neither applies; the budgeter falls back to its tier
)

// applyContextWindow resolves this turn's context window and records it, with its source, on the
// builder. ONE site, consumed by both adapters: the two call sites held identical code, and a
// window rule that is written twice is a window rule that will be corrected once.
func applyContextWindow(ctx context.Context, svc *llm.Service, cb *agent.ContextBuilder, bundledCtxSize int) {
	primary := plannedModel(ctx, svc, cb.Tools())
	cb.SetModelContextWindow(effectiveContextWindow(primary, bundledCtxSize, svc.RouteServedByLocalChatHost(primary)))
	cb.SetContextWindowProvenance(primary, bundledCtxSize)
}

// effectiveContextWindow resolves the context window fed to the budgeter, and names where the
// number came from.
//
// servedLocally must be decided from the ROUTE'S ENDPOINT (llm.Service.RouteServedByLocalChatHost)
// and never from the provider's name. The sidecar's real --ctx-size wins over the static table,
// because the table is a guess and the sidecar is the server that will 400 on overflow.
func effectiveContextWindow(primary string, bundledCtxSize int, servedLocally bool) (int, string) {
	return clampContextWindow(llm.ContextWindowForModel(primary), bundledCtxSize, servedLocally)
}

// clampContextWindow is the pure window-selection rule (see effectiveContextWindow).
//
// A locally-served route takes the sidecar's --ctx-size UNCONDITIONALLY. The previous rule took
// the min of the sidecar size and the static table, which looks conservative and is not: the
// table is a substring guess off the model name, and on vince it guessed 8192 for gemma on a
// 16384 server, so the min threw away half the serving window on every turn for three days. The
// sidecar number is not a theoretical capacity to be bounded by a second opinion. It is the
// window the server was started with and the only window it will accept.
func clampContextWindow(staticWindow, bundledCtxSize int, servedLocally bool) (int, string) {
	if servedLocally && bundledCtxSize > 0 {
		return bundledCtxSize, windowSourceSidecar
	}
	if staticWindow > 0 {
		return staticWindow, windowSourceTable
	}
	return 0, windowSourceUnknown
}

// sessionBoundaryKey returns the session's per-session HMAC trust-boundary signing secret,
// generating it on the session's first turn and reusing it for every later turn. Per-SESSION
// rotation is the defense-in-depth second layer behind the deterministic forged-boundary I/O
// strip: a leaked [BOUNDARY] sig dies at the session boundary instead of surviving the whole
// process lifetime. Per-session (not per-turn) keeps the signed system-prompt prefix
// byte-stable within the session, preserving its KV-cache (no per-turn prompt recompute).
// The same key signs the prompt (promptCfg.BoundaryKey) and verifies that turn's output
// (loopCfg.BoundarySecret), as the boundary protocol requires.
func sessionBoundaryKey(sess *session.Session) ([]byte, error) {
	if key := sess.BoundaryKey(); len(key) > 0 {
		return key, nil
	}
	key, err := newBoundarySecret()
	if err != nil {
		return nil, fmt.Errorf("generate session trust-boundary key: %w", err)
	}
	sess.SetBoundaryKey(key)
	return key, nil
}

func (a *executorAdapter) RunLoop(ctx context.Context, sess *session.Session) (string, int, error) {
	promptCfg := a.promptConfig
	promptCfg.Skills = skillNamesForPrompt(sess, a.skillNames)
	key, err := a.boundaryKeys.keyFor(sess)
	if err != nil {
		return "", 0, err
	}
	promptCfg.BoundaryKey = key
	ctxBuilder := buildAgentContext(ctx, sess, a.store, a.tools, a.embedClient, a.toolSearchCfg, promptCfg, a.budgetCfg, a.cacheCfg, a.useDigest)
	applyContextWindow(ctx, a.llmSvc, ctxBuilder, a.bundledChatCtxSize)

	loopCfg := agent.DefaultLoopConfig()
	loopCfg.MaxTurns = effectiveMaxTurns(a.maxReactTurns, loopCfg.MaxTurns)
	loopCfg.ToolResultContextBytes = a.toolResultContextBytes
	loopCfg.ParallelToolWorkers = a.parallelToolWorkers
	loopCfg.MaxLoopDuration = effectiveLoopDuration(a.maxTurnDuration, sess, loopCfg.MaxLoopDuration, a.llmSvc.ModelCallTimeout(a.llmSvc.Primary()))
	// Output trust-boundary verification must use the SAME key that tagged the
	// system prompt (promptCfg.BoundaryKey), or model output can't be checked
	// against forged boundaries.
	loopCfg.BoundarySecret = promptCfg.BoundaryKey
	loopCfg.ThreatCautionCeiling = a.threatCautionCeiling
	loopCfg.ReceiptRetentionMaxCount = a.receiptRetentionMaxCount
	loopCfg.BrowserActuation = a.browserActuation
	loopCfg.BashUnconfined = a.bashUnconfined
	loopCfg.BashExtraWritableRoots = a.bashExtraWritableRoots
	deps := agent.LoopDeps{
		LLM:        a.llmSvc,
		Tools:      a.tools,
		Recorder:   a.toolRecorder,
		Policy:     a.policy,
		Approvals:  a.approvals,
		Injection:  a.injection,
		Memory:     a.memMgr,
		Context:    ctxBuilder,
		Store:      a.store,
		LittleLamb: a.littleLamb,
		FetchAsset: fetchAssetProvider,
		Embedder:   a.embedClient,
	}
	// Inject the managed browser only when one exists: assigning a typed-nil
	// *browser.Browser into the BrowserActuator interface would make the interface
	// non-nil and defeat the tools' nil-actuator graceful degrade.
	if a.browser != nil {
		deps.Browser = a.browser
	}
	// a.identity is a real nil interface when no keystore, so a direct assign is safe (no typed-nil).
	deps.Identity = a.identity
	// informerForSession returns a real nil interface for a run with no channel scope, so the
	// loop correctly reads it as unattended (no typed-nil).
	deps.Informer = informerForSession(a.router, sess)
	deps.OverflowParker = a.overflowParker
	loop := agent.NewLoop(loopCfg, deps)

	content, err := loop.Run(ctx, sess)
	return content, loop.TurnCount(), err
}

// buildConstrainedCaller constructs the LittleLamb constrained tool-caller, or
// returns nil to leave native tool-calling unbacked. It is the DEFAULT-ON
// deterministic tool-caller whenever the bundled chat host is on (nil flag = on;
// ConstrainedCallerActive gates it), suppressed only by an explicit opt-out — it
// routes through the bundled chat sidecar's /completion grammar endpoint, so it is
// meaningless without that sidecar. The base URL is the same loopback host/port the
// chat sidecar provider uses (honoring the KOPOS_CHAT_SIDECAR_PORT override).
func buildConstrainedCaller(cfg *core.Config) *littlelamb.ConstrainedCaller {
	if cfg == nil {
		return nil
	}
	host := cfg.Models.LocalChatHost
	if !host.ConstrainedCallerActive() {
		return nil
	}
	port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
	return littlelamb.New(llm.SidecarBaseURL(port), true)
}

// effectiveMaxTurns resolves the ReAct turn ceiling for one run. agent.autonomy_max_react_turns is
// the operator's lever on run length; it was VALIDATED but never consumed while the loop used a
// hardcoded ceiling, so an operator who raised or lowered it saw no effect. 0 (and any non-positive
// leftover) means AUTO: keep the built-in default rather than collapsing the run to zero turns.
func effectiveMaxTurns(configured, fallback int) int {
	if configured > 0 {
		return configured
	}
	return fallback
}

func effectiveLoopDuration(configured time.Duration, sess *session.Session, fallback time.Duration, modelCallTimeout time.Duration) time.Duration {
	duration := configured
	if duration <= 0 {
		duration = fallback
	}
	if duration <= 0 {
		duration = 300 * time.Second
	}
	if minimum := minimumLoopDurationForTurn(sess); minimum > duration {
		duration = minimum
	}
	// Floor the deadline by the model's own turn budget so a slow local model is
	// not killed mid-call by a model-blind global budget (a single qwen3:14b
	// inference can exceed the 90s AutonomyMaxTurnDurationSecs default). 0 means
	// the model's provider is unknown — leave the configured budget alone.
	if modelFloor := llm.TurnBudgetForCallTimeout(modelCallTimeout); modelFloor > duration {
		duration = modelFloor
	}
	return duration
}

func minimumLoopDurationForTurn(sess *session.Session) time.Duration {
	if sess == nil {
		return 0
	}
	switch sess.TurnWeight() {
	case string(pipeline.TurnWeightHeavy):
		return 300 * time.Second
	}
	switch sess.TurnToolProfile() {
	case string(pipeline.ToolProfileFocusedAuthoring),
		string(pipeline.ToolProfileFocusedAnalysisAuthoring),
		string(pipeline.ToolProfileFocusedSourceCode):
		return 300 * time.Second
	default:
		return 0
	}
}

// streamAdapter wraps agent context builder deps → pipeline.StreamPreparer.
//
// v1.0.6: retriever and store were removed. See executorAdapter note.
// Also carries embedClient + toolSearchCfg for query-time tool
// pruning (
type streamAdapter struct {
	llmSvc        *llm.Service
	store         *db.Store
	tools         *agent.ToolRegistry
	embedClient   *llm.EmbeddingClient
	toolSearchCfg agenttools.ToolSearchConfig
	promptConfig  agent.PromptConfig
	budgetCfg     *core.ContextBudgetConfig
	cacheCfg      *core.CacheConfig
	useDigest     bool
	skillNames    func() []string
	// bundledChatCtxSize clamps the budget to the bundled sidecar ctx-size on the
	// bundled chat route (see effectiveContextWindow).
	bundledChatCtxSize int
	// boundaryKeys is the SHARED per-session HMAC key registry (see executorAdapter).
	boundaryKeys *boundaryKeyRegistry
}

func (a *streamAdapter) PrepareStream(ctx context.Context, sess *session.Session) (*llm.Request, error) {
	promptCfg := a.promptConfig
	if a.skillNames != nil {
		promptCfg.Skills = a.skillNames()
	}
	key, err := a.boundaryKeys.keyFor(sess)
	if err != nil {
		return nil, err
	}
	promptCfg.BoundaryKey = key
	ctxBuilder := buildAgentContext(ctx, sess, a.store, a.tools, a.embedClient, a.toolSearchCfg, promptCfg, a.budgetCfg, a.cacheCfg, a.useDigest)
	applyContextWindow(ctx, a.llmSvc, ctxBuilder, a.bundledChatCtxSize)
	req := ctxBuilder.BuildRequest(sess)
	req.Stream = true
	return req, nil
}

// bashUnconfined maps sandbox.confine_bash onto the loop's opt-out flag. It is the one place the
// negation lives, shared by every adapter construction site.
func bashUnconfined(s core.SandboxCfg) bool { return !s.ConfineBash }
