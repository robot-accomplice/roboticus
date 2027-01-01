// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"sync"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/browser"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
	"roboticus/internal/voice"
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
	cfgMu                  sync.RWMutex
	llmSvc                 *llm.Service
	store                  *db.Store
	tools                  *agent.ToolRegistry
	policy                 *policy.Engine
	approvals              *policy.ApprovalManager
	injection              *agent.InjectionDetector
	memMgr                 *memory.Manager
	embedClient            *llm.EmbeddingClient
	toolSearchCfg          agenttools.ToolSearchConfig
	promptConfig           agent.PromptConfig
	budgetCfg              *core.ContextBudgetConfig
	memoryBudgets          map[string]float64
	cacheCfg               *core.CacheConfig
	useDigest              bool
	lightTurnNoReasoning   bool
	maxTurnDuration        time.Duration
	maxReactTurns          int // agent.autonomy_max_react_turns; 0 = auto (core.DefaultMaxReactTurns)
	maxReadOnlyExploration int // agent.max_read_only_exploration; 0 = auto, <0 = disabled
	readOnlyHardCap        int // agent.read_only_hard_cap; 0 = auto (3*max_read_only_exploration), <0 = disabled
	// toolResultContextTokens bounds what one tool result may inject into context
	// (agent.tool_result_context_tokens; 0 = auto, negative disables).
	toolResultContextTokens int
	// parallelToolWorkers bounds concurrent parallel-safe tool calls per response (agent.parallel_tool_workers).
	parallelToolWorkers     int
	listDirectoryMaxEntries int
	readFileMaxBytes        int
	defaultAgentID          string
	voiceSpeechStyle        string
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
	// bashEnvPassthrough and protectedPaths carry sandbox.env_passthrough and Config.ProtectedPaths
	// into each turn's bash (KOP-313).
	bashEnvPassthrough []string
	protectedPaths     []string
	// untrustedTaintOff carries security.untrusted_taint, inverted so a site that forgets to set it
	// keeps the gate on (KOP-311).
	untrustedTaintOff bool

	toolRecorder agent.ToolCallRecorder
	skillNames   func() []string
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

	// subagentsCfg bounds isolated child subagent execution (KOP-314).
	subagentsCfg   core.SubagentsConfig
	subagentOnce   sync.Once
	subagentRunner *agent.SubagentRunnerImpl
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

// applyContextWindow resolves this turn's context window and records it, with its source, on the
// builder. ONE site, consumed by both adapters: the two call sites held identical code, and a
// window rule that is written twice is a window rule that will be corrected once.
func applyContextWindow(ctx context.Context, svc *llm.Service, cb *agent.ContextBuilder, bundledCtxSize int) {
	primary := plannedModel(ctx, svc, cb.Tools())
	// The Service resolves the window (sidecar, a local server's own report, then the name table), so
	// the budget and the dispatch guard read one answer.
	cb.SetModelContextWindow(svc.ContextWindowForRoute(primary))
	cb.SetContextWindowProvenance(primary, bundledCtxSize)
}

func (a *executorAdapter) RunLoop(ctx context.Context, sess *session.Session) (string, int, error) {
	promptCfg := a.promptConfig
	promptCfg.Skills = skillNamesForPrompt(sess, a.skillNames)
	promptCfg.ImageSupport = string(a.llmSvc.ImageSupport(ctx, a.llmSvc.Primary()))
	ctxBuilder := buildAgentContext(ctx, sess, a.store, a.tools, a.embedClient, a.toolSearchCfg, promptCfg, a.budgetCfg, a.cacheCfg, a.useDigest)
	applyContextWindow(ctx, a.llmSvc, ctxBuilder, a.bundledChatCtxSize)

	a.cfgMu.RLock()
	maxReactTurns := a.maxReactTurns
	maxReadOnlyExploration := a.maxReadOnlyExploration
	readOnlyHardCap := a.readOnlyHardCap
	lightTurnNoReasoning := a.lightTurnNoReasoning
	toolResultContextTokens := a.toolResultContextTokens
	parallelToolWorkers := a.parallelToolWorkers
	maxTurnDuration := a.maxTurnDuration
	threatCautionCeiling := a.threatCautionCeiling
	receiptRetentionMaxCount := a.receiptRetentionMaxCount
	listDirectoryMaxEntries := a.listDirectoryMaxEntries
	readFileMaxBytes := a.readFileMaxBytes
	defaultAgentID := a.defaultAgentID
	voiceSpeechStyle := a.voiceSpeechStyle
	bashExtraWritableRoots := append([]string(nil), a.bashExtraWritableRoots...)
	protectedPaths := append([]string(nil), a.protectedPaths...)
	untrustedTaintOff := a.untrustedTaintOff
	a.cfgMu.RUnlock()
	ctxBuilder.SetLightTurnNoReasoning(lightTurnNoReasoning)
	ctxBuilder.SetForceNoReasoning(core.ForceNoReasoningFromCtx(ctx))
	if hint := voice.SpeechStylePromptHint(voiceSpeechStyle, sess.Channel); hint != "" {
		ctxBuilder.AppendDynamicGroundingTail(hint)
	}

	loopCfg := agent.DefaultLoopConfig()
	loopCfg.MaxTurns = effectiveMaxTurns(maxReactTurns, loopCfg.MaxTurns)
	if capTurns := core.MaxReactTurnsFromCtx(ctx); capTurns > 0 && (loopCfg.MaxTurns <= 0 || capTurns < loopCfg.MaxTurns) {
		loopCfg.MaxTurns = capTurns
	}
	if maxReadOnlyExploration < 0 {
		loopCfg.MaxReadOnlyExploration = 0
	} else if maxReadOnlyExploration > 0 {
		loopCfg.MaxReadOnlyExploration = maxReadOnlyExploration
	}
	loopCfg.ReadOnlyHardCap = readOnlyHardCap
	loopCfg.ToolResultContextTokens = toolResultContextTokens
	loopCfg.ParallelToolWorkers = parallelToolWorkers
	loopCfg.MaxLoopDuration = effectiveLoopDuration(maxTurnDuration, sess, loopCfg.MaxLoopDuration, a.llmSvc.ModelCallTimeout(a.llmSvc.Primary()))
	// Output trust-boundary verification must use the SAME key that tagged the
	// system prompt (promptCfg.BoundaryKey), or model output can't be checked
	// against forged boundaries.
	loopCfg.BoundarySecret = promptCfg.BoundaryKey
	loopCfg.ThreatCautionCeiling = threatCautionCeiling
	loopCfg.ReceiptRetentionMaxCount = receiptRetentionMaxCount
	loopCfg.ListDirectoryMaxEntries = listDirectoryMaxEntries
	loopCfg.ReadFileMaxBytes = readFileMaxBytes
	loopCfg.DefaultAgentID = defaultAgentID
	loopCfg.BrowserActuation = a.browserActuation
	loopCfg.BashUnconfined = a.bashUnconfined
	loopCfg.BashExtraWritableRoots = bashExtraWritableRoots
	loopCfg.BashEnvPassthrough = a.bashEnvPassthrough
	loopCfg.ProtectedPaths = protectedPaths
	loopCfg.UntrustedTaintOff = untrustedTaintOff
	loopCfg.DisableMemoryIngest = core.MemoryIngestDisabledFromCtx(ctx)
	loopCfg.MemoryBudgets = a.memoryBudgets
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
	deps.SubagentRunner = a.ensureSubagentRunner(loopCfg)
	loop := agent.NewLoop(loopCfg, deps)

	content, err := loop.Run(ctx, sess)
	return content, loop.TurnCount(), err
}

// ApplyHotConfig live-applies hot-reloadable execution and security fields from
// next without restarting the daemon (KOP-84).
func (a *executorAdapter) ApplyHotConfig(next *core.Config) {
	if a == nil || next == nil {
		return
	}
	a.cfgMu.Lock()
	a.maxReactTurns = next.Agent.AutonomyMaxReactTurns
	a.maxReadOnlyExploration = next.Agent.MaxReadOnlyExploration
	a.readOnlyHardCap = next.Agent.ReadOnlyHardCap
	a.lightTurnNoReasoning = next.Models.LightTurnNoReasoning
	a.maxTurnDuration = time.Duration(next.Agent.AutonomyMaxTurnDurationSecs) * time.Second
	a.toolResultContextTokens = next.Agent.ToolResultContextTokens
	a.parallelToolWorkers = next.Agent.ParallelToolWorkers
	a.threatCautionCeiling = core.ClaimSecurityConfigFromConfig(next).ThreatCautionCeiling
	a.receiptRetentionMaxCount = next.Browser.ReceiptRetentionMaxCount
	a.listDirectoryMaxEntries = next.Agent.ListDirectoryMaxEntries
	a.readFileMaxBytes = next.Agent.ReadFileMaxBytes
	a.defaultAgentID = next.Agent.ID
	a.voiceSpeechStyle = next.Voice.SpeechStyle
	a.bashExtraWritableRoots = append([]string(nil), next.Sandbox.AllowedPaths...)
	a.protectedPaths = append([]string(nil), next.ProtectedPaths()...)
	a.untrustedTaintOff = !next.Security.UntrustedTaint
	a.cfgMu.Unlock()
}

func (a *executorAdapter) ensureSubagentRunner(baseLoopCfg agent.LoopConfig) *agent.SubagentRunnerImpl {
	a.subagentOnce.Do(func() {
		var browserActuator agenttools.BrowserActuator
		if a.browser != nil {
			browserActuator = a.browser
		}
		a.subagentRunner = agent.NewSubagentRunner(agent.SubagentRunnerDeps{
			LLM:         a.llmSvc,
			Tools:       a.tools,
			Recorder:    a.toolRecorder,
			Policy:      a.policy,
			Approvals:   a.approvals,
			Injection:   a.injection,
			Store:       a.store,
			Embedder:    a.embedClient,
			Browser:     browserActuator,
			Identity:    a.identity,
			BaseLoopCfg: baseLoopCfg,
			BasePrompt:  a.promptConfig,
			Config:      a.subagentsCfg,
		})
	})
	return a.subagentRunner
}

// buildConstrainedCaller constructs the LittleLamb constrained tool-caller, or
// returns nil to leave native tool-calling unbacked. It is the DEFAULT-ON
// deterministic tool-caller whenever the bundled chat host is on (nil flag = on;
// ConstrainedCallerActive gates it), suppressed only by an explicit opt-out — it
// routes through the bundled chat sidecar's /completion grammar endpoint, so it is
// meaningless without that sidecar. The base URL is the same loopback host/port the
// chat sidecar provider uses (honoring the ROBOTICUS_CHAT_SIDECAR_PORT override).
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
	case string(turnpolicy.TurnWeightHeavy):
		return 300 * time.Second
	}
	switch sess.TurnToolProfile() {
	case string(turnpolicy.ToolProfileFocusedAuthoring),
		string(turnpolicy.ToolProfileFocusedAnalysisAuthoring),
		string(turnpolicy.ToolProfileFocusedSourceCode):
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
	bundledChatCtxSize   int
	lightTurnNoReasoning bool
}

func (a *streamAdapter) PrepareStream(ctx context.Context, sess *session.Session) (*llm.Request, error) {
	promptCfg := a.promptConfig
	if a.skillNames != nil {
		promptCfg.Skills = a.skillNames()
	}
	ctxBuilder := buildAgentContext(ctx, sess, a.store, a.tools, a.embedClient, a.toolSearchCfg, promptCfg, a.budgetCfg, a.cacheCfg, a.useDigest)
	ctxBuilder.SetLightTurnNoReasoning(a.lightTurnNoReasoning)
	ctxBuilder.SetForceNoReasoning(core.ForceNoReasoningFromCtx(ctx))
	applyContextWindow(ctx, a.llmSvc, ctxBuilder, a.bundledChatCtxSize)
	req := ctxBuilder.BuildRequest(sess)
	req.Stream = true
	return req, nil
}

// bashUnconfined maps sandbox.confine_bash onto the loop's opt-out flag. It is the one place the
// negation lives, shared by every adapter construction site.
func bashUnconfined(s core.SandboxCfg) bool { return !s.ConfineBash }

// memoryBudgetsFromConfig builds the tier-keyed budget map consumed by the memory_stats tool
// (KOP-183). Keys match the tier names queried in introspection_status.go.
func memoryBudgetsFromConfig(m core.MemoryConfig) map[string]float64 {
	return map[string]float64{
		"working_memory":      m.WorkingBudget,
		"episodic_memory":     m.EpisodicBudget,
		"semantic_memory":     m.SemanticBudget,
		"procedural_memory":   m.ProceduralBudget,
		"relationship_memory": m.RelationshipBudget,
	}
}
