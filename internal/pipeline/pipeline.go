package pipeline

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"kopos/internal/agent"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/productknowledge"
)

const persistenceFlushTimeout = 5 * time.Second

// balanceProbeBudget bounds the diagnostics balance probe, which is an external HTTP call
// folded into the turn record. It is deliberately its OWN budget rather than a share of
// persistenceFlushTimeout: a probe running on the write's budget can consume all of it, and
// because the events are drained before the write they are not retried, so a slow balance
// endpoint would cost the entire diagnostics record on the failure path.
const balanceProbeBudget = 5 * time.Second

// Outcome represents the result of a pipeline run.
type Outcome struct {
	SessionID          string `json:"session_id"`
	MessageID          string `json:"message_id"`
	Content            string `json:"content"`
	Model              string `json:"model,omitempty"`
	TokensIn           int    `json:"tokens_in,omitempty"`
	TokensOut          int    `json:"tokens_out,omitempty"`
	ReactTurns         int    `json:"react_turns,omitempty"`
	Stream             bool   `json:"stream,omitempty"`
	ModelShiftFrom     string `json:"model_shift_from,omitempty"`
	ModelShiftTo       string `json:"model_shift_to,omitempty"`
	ModelShiftWarning  string `json:"model_shift_warning,omitempty"`
	ModelShiftDegraded bool   `json:"model_shift_degraded,omitempty"`
	// ResponseRejected is true when the shipped content is framework-authored
	// (guard/verifier blocker, typed-evidence recovery, or similar) rather than
	// the model's evaluable answer. Benchmark exercise scoring must not treat
	// these rows as model-quality evidence.
	ResponseRejected bool `json:"response_rejected,omitempty"`
	// ContentOrigin is empty for a model answer and ContentOriginFrameworkFailureNotice when the
	// FRAMEWORK wrote this turn's text (an honest-limitation notice, a synthesis). It is the same
	// marker the HTTP terminal-failure path already sets, carried here so it covers the turns that
	// finalize NORMALLY with framework prose -- the loop's own fallbacks, which reached gates
	// indistinguishable from model answers and were graded as such (KOP-189 (#437); 4 of 9 turns in the
	// 2026-08-12 local-chat-host soak).
	ContentOrigin string `json:"content_origin,omitempty"`

	// Parked is true when the turn yielded at a gated tool call awaiting async approval
	// (yield-resume). It is NOT a failure and NOT an answer: Content is empty, so no reply
	// is sent, and a reconciler resumes the turn once the operator approves. Callers key on
	// this to distinguish an intentional park from an empty answer.
	Parked bool `json:"parked,omitempty"`

	// Trace artifacts (not serialized to clients — used for pipeline-internal persistence).
	reactTrace      *ReactTrace      `json:"-"`
	inferenceParams *InferenceParams `json:"-"`

	// StreamRequest is the fully-prepared LLM request for streaming inference.
	// Set when InferenceMode is InferenceStreaming and the pipeline has prepared
	// full context (session history, memory, tools, system prompt). The SSE handler
	// must use this instead of building its own request, to avoid context divergence.
	StreamRequest *llm.Request `json:"-"`

	// TurnID is the pre-created turn record ID. Used by FinalizeStream to
	// run post-turn work (memory ingest, embedding, observer dispatch,
	// assistant message storage) after streaming completes.
	TurnID string `json:"-"`

	// streamSession holds the session reference for post-stream finalization.
	// Not exported — only used by the pipeline's FinalizeStream method.
	streamSession *Session `json:"-"`

	// streamConfig holds the pipeline config for post-stream finalization.
	streamConfig *Config `json:"-"`

	// streamDiagnostics carries the same turn diagnostics recorder used by the
	// pre-stream pipeline path so post-stream finalization cannot fork RCA truth.
	streamDiagnostics *TurnDiagnosticsRecorder `json:"-"`
}

// StreamContext returns ctx carrying this turn's diagnostics recorder as the inference observer, so
// the stream route's model call is recorded in the turn (attempts, final model, exact request body).
// The route calls the model with its own HTTP context; without this, a streamed turn was stored with
// inference_attempts=0 and no final_model (2026-09-30, v1.7.0 RCA). Nil-safe.
func (o *Outcome) StreamContext(ctx context.Context) context.Context {
	if o == nil || o.streamDiagnostics == nil {
		return ctx
	}
	return llm.WithInferenceObserver(ctx, o.streamDiagnostics)
}

// Input is the raw request to the pipeline.
type Input struct {
	Content       string
	ContentParts  []llm.ContentPart
	SessionID     string // empty for auto-resolution
	TurnID        string // optional caller-supplied correlation identity
	AgentID       string
	AgentName     string
	Platform      string // channel platform name
	SenderID      string // channel sender identifier
	ChatID        string // channel chat identifier
	ModelOverride string // force a specific model, bypassing router
	NoEscalate    bool   // disable routing escalation/fallback contamination for benchmark paths
	// ReadOnlyToolSurface confines the turn's tools to read-only operations.
	// Set for autonomous agency actions whose approved action class is read-only
	// (observe/summarize/diagnose) so a summarize/diagnose run cannot reach
	// state-changing tools (RCA 2026-06-09: a summarize approval spawned
	// self-funding workflows via orchestrate-subagents/retry-task).
	ReadOnlyToolSurface bool
	// Autonomous marks an agency/cron-executed turn (not a user message). Guards
	// that exist to protect a human conversation (the capability-denial
	// false-denial) are exempted so an honest "I can't fully do this autonomous
	// task" completes instead of being retried into exhaustion.
	Autonomous bool
	// PreferLocalModel requests a local model for THIS turn (resolved via
	// findLocalModel -> ModelOverride, which bypasses the router's
	// capability-evidence ignore; empty local -> cloud fallback). Set by the
	// agency executor from AgencyConfig.PreferLocalModel; it is honored ONLY on
	// Autonomous turns (see preferLocalModelForTurn) so it can never bleed into an
	// interactive user turn and route a human conversation to a weaker local model.
	PreferLocalModel bool
	Claim            *ChannelClaimContext
	// SharedChat marks an inbound message from a chat that holds more than one sender
	// (a Telegram group). The session is scoped to the chat, not the sender, so every
	// member's text lands in it with role "user". Carried so the approval path can
	// refuse to treat a role "user" message as proof the operator wrote it.
	SharedChat bool
	// CronCreatorAuthority, when set, caps the turn's authority at the stored authority of
	// whoever created or last changed the cron job being run (schedule.CronJob.CreatorAuthority).
	// PresetCron alone resolves to SelfGenerated, which clears the RiskDangerous gate, so
	// without this cap a Peer could write a job whose payload later ran with bash available.
	// Every cron run path sets it; nil leaves other PresetCron users (agency) uncapped.
	CronCreatorAuthority *core.AuthorityLevel
	// ResumeApprovalID, when set, marks this as a yield-resume turn: after the session is
	// loaded, the pipeline reconstructs the previously-suspended gated tool call from this
	// approval row and seeds it onto the session so the loop dispatches it directly (the
	// reload projection drops tool messages, so the call cannot be recovered from history).
	// Set only by the approval reconciler.
	ResumeApprovalID string
}

// preferLocalModelForTurn reports whether a turn should resolve to a local model.
// The global PreferLocalModel applies to every turn; the agency-scoped per-turn
// flag applies ONLY to autonomous turns, so the agency cost control can never
// bleed into an interactive user turn.
func preferLocalModelForTurn(globalPreferLocal, autonomous, turnPreferLocal bool) bool {
	return globalPreferLocal || (autonomous && turnPreferLocal)
}

// Runner is the interface for executing the pipeline.
// Routes and tests should depend on this interface, not the concrete Pipeline.
type Runner interface {
	Run(ctx context.Context, cfg Config, input Input) (*Outcome, error)
}

// DashboardNotifier publishes typed events to the dashboard WebSocket bus.
// The api.EventBus satisfies this interface — defined here to avoid circular imports.
type DashboardNotifier interface {
	PublishEvent(eventType string, data any)
}

// CapabilitySummarizer provides a compact runtime-owned capability summary for
// introspection-style fast paths.
type CapabilitySummarizer interface {
	Summarize(ctx context.Context, session *Session, query string) string
}

// ConfiguredAccessSummarizer provides runtime-owned integration access truth
// for personal-data surfaces such as calendar and email.
type ConfiguredAccessSummarizer interface {
	SummarizeConfiguredAccess(ctx context.Context, session *Session, query string) string
}

// ProductKnowledgeGrounder decides whether one source-backed documentation passage is about the
// turn (productknowledge.Grounder). Every decision is recorded, granted or not.
type ProductKnowledgeGrounder interface {
	Ground(ctx context.Context, query string) productknowledge.Grounding
}

// StreamFinalizer runs post-turn work after streaming completes.
// Connectors MUST call this after assembling the full streamed content,
// or streaming turns will silently lose memory ingestion, embedding
// generation, observer dispatch, and assistant message storage.
type StreamFinalizer interface {
	FinalizeStream(ctx context.Context, outcome *Outcome, assembledContent string) error
	// FailStream records a stream that failed before content and stores the turn's diagnostics.
	FailStream(ctx context.Context, outcome *Outcome, streamErr error)
}

// Ensure *Pipeline satisfies Runner at compile time.
var _ Runner = (*Pipeline)(nil)

// Pipeline is the unified factory. Connectors call Run() with a Config preset
// and an Input — the pipeline handles everything else.
type Pipeline struct {
	store        *db.Store
	modelHistory modelSelectionHistory
	llmSvc       *llm.Service
	// balanceProbe is the provider-balance lookup folded into turn diagnostics. It is a
	// field rather than a direct llmSvc method call so the diagnostics write path can be
	// exercised with a probe that behaves badly (slow, failing) without standing up an
	// llm.Service. Nil means UNKNOWN and the fold skips it, which is the same meaning
	// llmSvc == nil already carried.
	//
	// Introduced because the first test for the probe/persistence budget split could not
	// fail: it called the fold helper directly, so the ordering inside storeTurnDiagnostics
	// was never exercised and the pre-fix body passed it verbatim. The missing seam is the
	// same reason the original KOP-191 (#439) defects were only catchable at the database.
	balanceProbe    func(context.Context, string) *bool
	injection       InjectionChecker
	retriever       MemoryRetriever
	skills          SkillMatcher
	executor        ToolExecutor
	ingestor        Ingestor
	refiner         NicknameRefiner
	streamer        StreamPreparer
	pruner          ToolPruner
	guards          *GuardChain
	guardRegistry   *GuardRegistry
	usePresetGuards bool
	bgWorker        *core.BackgroundWorker
	dedup           *DedupTracker
	tasks           *TaskTracker
	turnCanceller   *TurnCanceller
	botCmds         *BotCommandHandler
	embeddings      *llm.EmbeddingClient
	// certaintyClass is the embedding-backed semantic claim certainty
	// classifier (M6 follow-on). Built once per pipeline so the corpus
	// embedding cost is amortised across every turn.
	certaintyClass   *llm.SemanticClassifier
	guardSemantic    *GuardSemanticClassifier
	intentSemantic   *SemanticIntentClassifier
	turnClassifier   *TurnClassifier
	errBus           *core.ErrorBus
	dashboard        DashboardNotifier
	slowPathNotifier SlowPathNotifier
	// toolWorkLedgerEntries is session.tool_work_ledger_entries: how many prior actions a rebuilt
	// session replays as work already done (0 = auto, negative disables).
	toolWorkLedgerEntries int
	capabilities          CapabilitySummarizer
	configuredAccess      ConfiguredAccessSummarizer
	productKnowledge      ProductKnowledgeGrounder
	groundingJudge        *GroundingJudge
	groundingJudgeEnabled bool
	delegationDisabled    bool
	workspace             string   // agent workspace root — propagated to sessions for tool sandbox
	currentRoot           string   // current repository / process working directory for source-backed code turns
	allowedPaths          []string // extra paths outside workspace that tools may access
	obsidianVault         string   // configured Obsidian vault root for authoring destination resolution
	checkpointPolicy      CheckpointPolicy
	// securityClaimCfg holds the config-derived authority levels
	// (security.allowlist_authority / trusted_authority / api_authority) used by
	// the claim resolver. Built once from core.Config at construction so the
	// operator's authority knobs actually govern runtime claim resolution instead
	// of the hardcoded defaults.
	securityClaimCfg core.ClaimSecurityConfig
	sessionLocksMu   sync.Mutex
	sessionLocks     map[string]*pipelineSessionLock
	// slowPathSessions records session IDs that have already seen the slow-path
	// "still working" interstitial, so it fires once per CONVERSATION, not once per
	// turn (consecutive slow turns previously repeated it). Bounded (slowPathSessionsCap)
	// so a long-lived daemon cannot leak. Written/read under slowPathSessionsMu.
	slowPathSessionsMu sync.Mutex
	slowPathSessions   map[string]struct{}
}

// slowPathSessionsCap bounds the slow-path dedup set. On overflow the set resets, so the
// worst case is one extra interstitial for an already-informed session — never a leak.
const slowPathSessionsCap = 4096

type pipelineSessionLock struct {
	mu   sync.Mutex
	refs int
}

// PipelineDeps bundles dependencies for the Pipeline.
type PipelineDeps struct {
	Store      *db.Store
	LLM        *llm.Service
	Injection  InjectionChecker
	Retriever  MemoryRetriever
	Skills     SkillMatcher
	Executor   ToolExecutor
	Ingestor   Ingestor
	Refiner    NicknameRefiner
	Streamer   StreamPreparer
	Pruner     ToolPruner
	Guards     *GuardChain
	BGWorker   *core.BackgroundWorker
	Embeddings *llm.EmbeddingClient
	ErrBus     *core.ErrorBus
	Dashboard  DashboardNotifier
	// SlowPathNotifier delivers proactive in-flight "still working" notices to the
	// user's channel mid-turn (feedback_failure_ux_inform_not_giveup). Nil (the
	// zero value) is a safe no-op for tests and non-channel callers; the daemon
	// wires a concrete notifier that routes to the channel router.
	SlowPathNotifier SlowPathNotifier
	// ToolWorkLedgerEntries mirrors session.tool_work_ledger_entries (0 = auto, negative disables).
	ToolWorkLedgerEntries int
	Capabilities          CapabilitySummarizer
	Access                ConfiguredAccessSummarizer
	ProductKnowledge      ProductKnowledgeGrounder

	// DelegationDisabled stops the pipeline from dispatching delegated subagent
	// work (agent.delegation_enabled=false). Zero-value (false) preserves the
	// historical behavior — delegation enabled — for ad-hoc callers and tests; the
	// daemon sets it from !cfg.Agent.DelegationEnabled so the user's config flag
	// actually gates dispatch instead of only advertising a capability string.
	DelegationDisabled bool

	// Grounding judge configuration. There is no timeout here: an adjudication is
	// budgeted like any other call to the model it lands on (JudgeBudgetFromService).
	GroundingJudgeEnabled bool
	GroundingJudgeModel   string

	// Sandbox: workspace root and extra allowed paths propagated to every session.
	Workspace     string
	AllowedPaths  []string
	ObsidianVault string

	// SecurityClaimCfg carries the config-derived claim authority levels
	// (from core.ClaimSecurityConfigFromConfig). The zero value is the all-zero
	// (External) config; New() substitutes DefaultClaimSecurityConfig() when the
	// caller leaves it unset, so ad-hoc callers and tests keep today's behavior.
	SecurityClaimCfg core.ClaimSecurityConfig

	// Optional lifecycle policy. Nil means use package defaults so tests and
	// ad-hoc callers keep the historical behavior unless they opt in.
	CheckpointPolicy *CheckpointPolicy
}

// CheckpointPolicy controls periodic context checkpoint behavior.
type CheckpointPolicy struct {
	Enabled       bool
	IntervalTurns int
}

// New creates the unified pipeline.
func New(deps PipelineDeps) *Pipeline {
	bgw := deps.BGWorker
	if bgw == nil {
		bgw = core.NewBackgroundWorker(16)
	}
	cp := CheckpointPolicy{
		Enabled:       true,
		IntervalTurns: checkpointIntervalTurns,
	}
	currentRoot := ""
	if wd, err := os.Getwd(); err == nil {
		currentRoot = wd
	}
	if deps.CheckpointPolicy != nil {
		cp.Enabled = deps.CheckpointPolicy.Enabled
		if deps.CheckpointPolicy.IntervalTurns > 0 {
			cp.IntervalTurns = deps.CheckpointPolicy.IntervalTurns
		}
	}
	// The zero ClaimSecurityConfig (all-External grants) is never a meaningful
	// production config; treat it as "unset" and fall back to the hardcoded
	// defaults so ad-hoc callers and tests that don't supply SecurityClaimCfg keep
	// today's behavior. The daemon supplies the config-derived value.
	secClaimCfg := deps.SecurityClaimCfg
	if secClaimCfg == (core.ClaimSecurityConfig{}) {
		secClaimCfg = core.DefaultClaimSecurityConfig()
	}
	botCmds := NewBotCommandHandler(deps.LLM, deps.Store)
	// Give /status the embedder so it can report the active tier (semantic vs
	// n-gram fallback) instead of hiding a silently-degraded embedder.
	botCmds.embeddings = deps.Embeddings
	return &Pipeline{
		store:                 deps.Store,
		modelHistory:          db.NewModelSelectionRepository(deps.Store),
		llmSvc:                deps.LLM,
		balanceProbe:          balanceProbeFor(deps.LLM),
		injection:             deps.Injection,
		retriever:             deps.Retriever,
		skills:                deps.Skills,
		executor:              deps.Executor,
		ingestor:              deps.Ingestor,
		refiner:               deps.Refiner,
		streamer:              deps.Streamer,
		pruner:                deps.Pruner,
		guards:                deps.Guards,
		guardRegistry:         NewDefaultGuardRegistry(),
		usePresetGuards:       deps.Guards == nil,
		bgWorker:              bgw,
		dedup:                 NewDedupTracker(defaultDedupTTL),
		tasks:                 NewTaskTracker(),
		turnCanceller:         NewTurnCanceller(),
		embeddings:            deps.Embeddings,
		certaintyClass:        NewClaimCertaintyClassifier(deps.Embeddings),
		guardSemantic:         NewGuardSemanticClassifier(deps.Embeddings),
		intentSemantic:        NewSemanticIntentClassifier(deps.Embeddings),
		turnClassifier:        NewTurnClassifier(deps.Embeddings),
		errBus:                deps.ErrBus,
		dashboard:             deps.Dashboard,
		slowPathNotifier:      deps.SlowPathNotifier,
		toolWorkLedgerEntries: deps.ToolWorkLedgerEntries,
		capabilities:          deps.Capabilities,
		configuredAccess:      deps.Access,
		productKnowledge:      deps.ProductKnowledge,
		botCmds:               botCmds,
		groundingJudge: NewGroundingJudge(deps.LLM, deps.GroundingJudgeModel, JudgeBudgetFromService(deps.LLM)).
			WithSlowRoute(routeSlowFromService(deps.LLM), SkipOnSlowRoute),
		groundingJudgeEnabled: deps.GroundingJudgeEnabled,
		delegationDisabled:    deps.DelegationDisabled,
		workspace:             deps.Workspace,
		currentRoot:           currentRoot,
		allowedPaths:          deps.AllowedPaths,
		obsidianVault:         deps.ObsidianVault,
		checkpointPolicy:      cp,
		securityClaimCfg:      secClaimCfg,
	}
}

// TurnCanceller exposes the run-cancellation registry so a co-located surface (the listen session's
// barge-in) can cancel a turn this pipeline has in flight by its id. It is the SAME registry Run
// registers into, so a Cancel here stops the exact context that turn runs under.
func (p *Pipeline) TurnCanceller() *TurnCanceller {
	return p.turnCanceller
}

func (p *Pipeline) guardsForPreset(preset GuardSetPreset) *GuardChain {
	if preset == GuardSetNone {
		return nil
	}
	if p.usePresetGuards && p.guardRegistry != nil {
		chain := p.guardRegistry.Chain(preset)
		if chain == nil || chain.Len() == 0 {
			return nil
		}
		return chain
	}
	if p.guards != nil {
		return p.guards
	}
	if p.guardRegistry != nil {
		chain := p.guardRegistry.Chain(preset)
		if chain == nil || chain.Len() == 0 {
			return nil
		}
		return chain
	}
	return nil
}

// RunPipeline is the canonical package-level entry point for all connectors.
func RunPipeline(ctx context.Context, p Runner, cfg Config, input Input) (*Outcome, error) {
	out, err := p.Run(ctx, cfg, input)
	// Yield-resume: a turn that suspended at a gated tool call is PARKED, not failed. Map the
	// sentinel to a parked outcome (no error, empty content) so every caller sends no reply and
	// records no failure; the reconciler resumes the turn after approval.
	if err != nil && errors.Is(err, agent.ErrTurnSuspended) {
		return &Outcome{Parked: true}, nil
	}
	return out, err
}

// balanceProbeFor adapts the llm service to the diagnostics balance-probe signature,
// returning nil when there is no service so the fold skips the lookup entirely rather than
// calling through a service that cannot answer. Nil means UNKNOWN, never "funded".
func balanceProbeFor(svc *llm.Service) func(context.Context, string) *bool {
	if svc == nil {
		return nil
	}
	return svc.ProviderBalanceExhausted
}
