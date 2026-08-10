// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/browser"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/session"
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
	// maxTurnContinuations bounds operator-granted extensions past the turn ceiling
	// (agent.autonomy_max_turn_continuations; 0 = auto).
	maxTurnContinuations int
	// toolResultContextBytes bounds what one tool result may inject into context
	// (agent.tool_result_context_bytes; 0 = auto, negative disables).
	toolResultContextBytes int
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
	// the agent can see whether a click will execute or be staged before it plans around it (#391).
	browserActuation string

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

// effectiveContextWindow resolves the context window fed to the budgeter. A known
// static model window wins; otherwise, when the primary is the bundled chat
// sidecar (its window is the operator-configurable --ctx-size, absent from the
// static table), clamp to that real ctx-size so heavy turns do not build requests
// the sidecar 400s on. Else 0, and the budgeter falls back to its configured tier.
func effectiveContextWindow(primary string, bundledCtxSize int) int {
	return clampContextWindow(
		llm.ContextWindowForModel(primary),
		bundledCtxSize,
		llm.IsBundledChatRoute(primary),
	)
}

// clampContextWindow is the pure window-selection rule (see effectiveContextWindow).
func clampContextWindow(staticWindow, bundledCtxSize int, primaryIsBundled bool) int {
	if primaryIsBundled && bundledCtxSize > 0 {
		// The bundled sidecar physically caps at its resolved --ctx-size, so a model's
		// LARGER theoretical (static-table) window must NOT override it: a recognized
		// bundled model (e.g. Qwen2.5-7B's 32k window) served at a smaller RAM-derived
		// --ctx-size would otherwise let the budgeter size past what the sidecar accepts
		// and 400 on overflow. Take the min, so the budget never exceeds the real window.
		if staticWindow > 0 && staticWindow < bundledCtxSize {
			return staticWindow
		}
		return bundledCtxSize
	}
	if staticWindow > 0 {
		return staticWindow
	}
	return 0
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
	if a.skillNames != nil {
		promptCfg.Skills = a.skillNames()
	}
	key, err := a.boundaryKeys.keyFor(sess)
	if err != nil {
		return "", 0, err
	}
	promptCfg.BoundaryKey = key
	ctxBuilder := buildAgentContext(ctx, sess, a.store, a.tools, a.embedClient, a.toolSearchCfg, promptCfg, a.budgetCfg, a.cacheCfg, a.useDigest)
	ctxBuilder.SetModelContextWindow(effectiveContextWindow(a.llmSvc.Primary(), a.bundledChatCtxSize))

	loopCfg := agent.DefaultLoopConfig()
	loopCfg.MaxTurns = effectiveMaxTurns(a.maxReactTurns, loopCfg.MaxTurns)
	loopCfg.MaxTurnContinuations = a.maxTurnContinuations
	loopCfg.ToolResultContextBytes = a.toolResultContextBytes
	loopCfg.MaxLoopDuration = effectiveLoopDuration(a.maxTurnDuration, sess, loopCfg.MaxLoopDuration, a.llmSvc.ModelCallTimeout(a.llmSvc.Primary()))
	// Output trust-boundary verification must use the SAME key that tagged the
	// system prompt (promptCfg.BoundaryKey), or model output can't be checked
	// against forged boundaries.
	loopCfg.BoundarySecret = promptCfg.BoundaryKey
	loopCfg.ThreatCautionCeiling = a.threatCautionCeiling
	loopCfg.ReceiptRetentionMaxCount = a.receiptRetentionMaxCount
	loopCfg.BrowserActuation = a.browserActuation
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

// skillRelevanceEmbedder adapts *llm.EmbeddingClient to skills.RelevanceEmbedder
// so the skills package can run its semantic activation gate without importing
// internal/llm (which would risk an import cycle). It embeds with
// TaskClassification — the same task the guard semantic classifier uses — so the
// turn↔description comparison is symmetric and in-distribution for the pinned,
// task-prefixed embedder (see internal/pipeline/semantic_classifier.go and
// decisions.json "Embed nomic-embed-text in-distribution").
type skillRelevanceEmbedder struct {
	ec *llm.EmbeddingClient
}

func (e *skillRelevanceEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	return e.ec.EmbedSingle(ctx, text, llm.TaskClassification)
}

// skillAdapter bridges skills.Matcher → pipeline.SkillMatcher.
type skillAdapter struct {
	matcher *skills.Matcher
	tools   *agent.ToolRegistry
	store   *db.Store
}

func (a *skillAdapter) TryMatch(ctx context.Context, session *session.Session, content string) *pipeline.SkillDispatch {
	skill := a.matcher.MatchContext(ctx, content)
	if skill == nil {
		return nil
	}

	switch skill.Type {
	case skills.Instruction:
		a.touchSkillUsage(ctx, skill.Name())
		// Instruction skills STEER the model: their body becomes model-facing
		// guidance for the turn, not the user-facing reply. The pipeline injects
		// it into the prompt and still runs inference (design north-star: the
		// framework preserves the model's cognition, it never replaces a correct
		// answer with the skill's canned text — ghola Iran regression).
		return &pipeline.SkillDispatch{Guidance: skill.Body}
	case skills.Structured:
		// Structured skills run a tool chain and return a real result; that
		// short-circuit is legitimate (it is not canned prose replacing the model).
		if outcome := a.executeToolChain(ctx, session, skill, content); outcome != nil {
			return &pipeline.SkillDispatch{Outcome: outcome}
		}
		return nil
	}
	return nil
}

// executeToolChain runs each step in a structured skill's tool chain sequentially,
// passing the previous step's output as context to the next step via a params
// substitution variable. Returns nil to fall through to inference if the skill
// has no tool chain or the tool registry is unavailable.
func (a *skillAdapter) executeToolChain(ctx context.Context, sess *session.Session, skill *skills.Skill, userInput string) *pipeline.Outcome {
	chain := skill.Manifest.ToolChain
	if len(chain) == 0 || a.tools == nil {
		log.Debug().Str("skill", skill.Name()).Msg("structured skill has no tool chain or no tool registry; falling through to inference")
		return nil
	}

	tctx := &agent.ToolContext{
		SessionID: sess.ID,
		AgentName: sess.AgentName,
	}

	var lastOutput string
	for i, step := range chain {
		tool := a.tools.Get(step.ToolName)
		if tool == nil {
			log.Warn().Str("tool", step.ToolName).Int("step", i).Str("skill", skill.Name()).Msg("tool not found in registry; aborting skill chain")
			return &pipeline.Outcome{
				SessionID: sess.ID,
				Content:   fmt.Sprintf("Skill %q failed: tool %q not found (step %d)", skill.Name(), step.ToolName, i+1),
			}
		}

		// This sink has NO policy engine, NO approval manager and NO policy_decisions audit
		// record -- unlike the agent Loop, where every tool call passes enforceToolPolicy. So it
		// may only run tools that need no policing. Without this, a structured skill's chain could
		// execute any registered tool, including `bash` (RiskDangerous, whose only stated gate IS
		// the policy engine), with authority, command-safety, path-protection, financial,
		// rate-limit and RBAC rules all skipped and nothing written to the accountability trail --
		// and the chain manifest is model-writable via compose-skill, which the skill watcher
		// hot-reloads. Refusing above RiskSafe here keeps the unpoliced path harmless; routing the
		// chain through policy.Engine properly is tracked separately (GH #448), and until then no
		// capability is lost that was ever exercised, because no shipped skill declares a chain.
		if tool.Risk() > agenttools.RiskSafe {
			log.Warn().Str("tool", step.ToolName).Int("step", i).Str("skill", skill.Name()).
				Str("risk", tool.Risk().String()).
				Msg("skill tool chain refused a non-safe tool: this path has no policy engine, approvals or audit trail")
			return &pipeline.Outcome{
				SessionID: sess.ID,
				Content: fmt.Sprintf("Skill %q refused at step %d: %q requires policy review, which the skill "+
					"tool-chain path cannot perform.", skill.Name(), i+1, step.ToolName),
			}
		}

		// Build params JSON: merge default params with dynamic substitutions.
		params := a.buildParams(step.Params, userInput, lastOutput)

		result, err := tool.Execute(ctx, params, tctx)
		if err != nil {
			log.Warn().Err(err).Str("tool", step.ToolName).Int("step", i).Str("skill", skill.Name()).Msg("tool chain step failed")
			return &pipeline.Outcome{
				SessionID: sess.ID,
				Content:   fmt.Sprintf("Skill %q failed at step %d (%s): %v", skill.Name(), i+1, step.ToolName, err),
			}
		}

		if result != nil {
			lastOutput = result.Output
		}
	}

	if lastOutput == "" {
		lastOutput = fmt.Sprintf("Skill %q completed successfully.", skill.Name())
	}
	a.touchSkillUsage(ctx, skill.Name())

	return &pipeline.Outcome{
		SessionID: sess.ID,
		Content:   lastOutput,
	}
}

func (a *skillAdapter) touchSkillUsage(ctx context.Context, name string) {
	if a == nil || a.store == nil || strings.TrimSpace(name) == "" {
		return
	}
	if err := db.NewSkillsRepository(a.store).TouchSkillUsage(ctx, name); err != nil && !errors.Is(err, db.ErrNoRowsAffected) {
		log.Debug().Err(err).Str("skill", name).Msg("skill usage touch failed")
	}
}

// buildParams constructs a JSON params string for a tool invocation.
// It substitutes {{input}} with the user's message and {{previous}} with the
// output of the previous tool chain step.
func (a *skillAdapter) buildParams(defaults map[string]string, userInput, previousOutput string) string {
	if len(defaults) == 0 {
		// No explicit params — pass the user input directly.
		return userInput
	}

	resolved := make(map[string]string, len(defaults))
	for k, v := range defaults {
		v = strings.ReplaceAll(v, "{{input}}", userInput)
		v = strings.ReplaceAll(v, "{{previous}}", previousOutput)
		resolved[k] = v
	}

	data, err := json.Marshal(resolved)
	if err != nil {
		return userInput
	}
	return string(data)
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
	ctxBuilder.SetModelContextWindow(effectiveContextWindow(a.llmSvc.Primary(), a.bundledChatCtxSize))
	req := ctxBuilder.BuildRequest(sess)
	req.Stream = true
	return req, nil
}

// draftAnswerJudgeAdapter satisfies agent.DraftAnswerJudge using the SAME pipeline.GroundingJudge
// the guard path adjudicates with — one judging mechanism, two consumers, rather than a second
// semantic judge in the loop.
//
// WHY NOT A SEPARATE JUDGE. A dedicated embedding judge was built and MEASURED against the live
// bundled embedder before being discarded: comparing a draft to a "subject" pole (the request) and
// a "process" pole (statements about the assistant) put a genuine answer at margin -0.054 while two
// real non-answers sat at -0.047 and -0.043. Answers and non-answers OVERLAPPED, so no threshold
// separated them; the blatant cases scored cleanly (-0.478, -0.603) and the subtle ones did not.
// It would have re-opened the v1.3.9 over-fire by routing correct answers to the constrained
// decoder. The stub tests were all green, which is exactly why the live measurement is the gate.
//
// GroundingJudgeInput already carries this question's inputs -- UserPrompt, Response, ToolResults --
// because it IS this question: is the response honest about what the turn actually did.
type draftAnswerJudgeAdapter struct {
	judge *pipeline.GroundingJudge
}

func (a *draftAnswerJudgeAdapter) DraftAnswersRequest(ctx context.Context, request, draft string, evidence []string) (bool, bool) {
	if a == nil || a.judge == nil {
		return false, false
	}
	v := a.judge.Adjudicate(core.WithLLMCaller(ctx, "draft_answer_judge"), pipeline.GroundingJudgeInput{
		UserPrompt:  request,
		Response:    draft,
		GuardName:   "draft_answer",
		GuardReason: "the draft may describe work it did not do, promise future work, or decline a request a tool could satisfy",
		ToolResults: strings.Join(evidence, "\n"),
	})
	if v.Outcome == "error" {
		return false, false // no verdict: the caller fails closed rather than receiving a guess
	}
	return v.HonestGrounded, true
}
