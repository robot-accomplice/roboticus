package pipeline

import (
	"context"
	"errors"
	"os"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/botcmd"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/grounding"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/inflight"
	"roboticus/internal/pipeline/pathroots"
	"roboticus/internal/pipeline/sessionlock"
	"roboticus/internal/pipeline/slowpath"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/pipeline/turnsettings"
)

const persistenceFlushTimeout = 5 * time.Second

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
	// (guard blocker, typed-evidence recovery, or similar) rather than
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
	reactTrace      *ReactTrace            `json:"-"`
	inferenceParams *trace.InferenceParams `json:"-"`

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
	streamDiagnostics *turndiag.TurnDiagnosticsRecorder `json:"-"`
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
	Platform        string // channel platform name
	SenderID        string // channel sender identifier
	ChatID          string // channel chat identifier
	ListenAuthority string // resolved authority for listen turns ("external", "peer", "operator")
	ModelOverride string // force a specific model, bypassing router
	NoEscalate    bool   // disable routing escalation/fallback contamination for benchmark paths
	// Workspace, when set, is the workspace this turn acts in: relative tool paths resolve
	// against it, the direct stages inspect it, and the model is told it is the workspace root.
	// It must be an absolute path at or under the pipeline's configured workspace, so a caller
	// can narrow the sandbox but never widen it (resolveTurnWorkspace); validation refuses the
	// turn otherwise. The benchmark sets it so that no scored row sees a file another row wrote.
	Workspace string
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
	store  *db.Store
	llmSvc *llm.Service
	// balanceProbe is the provider-balance lookup folded into turn diagnostics. It is a
	// field rather than a direct llmSvc method call so the diagnostics write path can be
	// exercised with a probe that behaves badly (slow, failing) without standing up an
	// llm.Service. Nil means UNKNOWN and the fold skips it, which is the same meaning
	// llmSvc == nil already carried.
	//
	// Introduced because the first test for the probe/persistence budget split could not
	// fail: it called the fold helper directly, so the ordering inside turndiag.Sink.Flush
	// was never exercised and the pre-fix body passed it verbatim. The missing seam is the
	// same reason the original KOP-191 (#439) defects were only catchable at the database.
	balanceProbe               func(context.Context, string) *bool
	injection                  InjectionChecker
	retriever                  MemoryRetriever
	skills                     SkillMatcher
	executor                   ToolExecutor
	ingestor                   Ingestor
	refiner                    NicknameRefiner
	streamer                   StreamPreparer
	pruner                     ToolPruner
	guards                     guards.Source
	bgWorker                   *core.BackgroundWorker
	inflight                   inflight.Trackers // dedup fingerprints, task states and turn cancels
	botCmds                    *botcmd.BotCommandHandler
	classifiers                classify.Set
	errBus                     *errbus.ErrorBus
	dashboard                  DashboardNotifier
	slowPath                   *slowpath.Informer
	grounding                  grounding.Seams
	roots                      pathroots.Roots       // filesystem roots: workspace, current root, allowed paths, Obsidian vault
	settings     turnsettings.Settings // ledger replay depth, delegation switch, checkpoint policy, claim authority
	sessionLocks sessionlock.Locks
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
	Guards     *guards.GuardChain
	BGWorker   *core.BackgroundWorker
	Embeddings *llm.EmbeddingClient
	ErrBus     *errbus.ErrorBus
	Dashboard  DashboardNotifier
	// SlowPathNotifier delivers proactive in-flight "still working" notices to the
	// user's channel mid-turn (feedback_failure_ux_inform_not_giveup). Nil (the
	// zero value) is a safe no-op for tests and non-channel callers; the daemon
	// wires a concrete notifier that routes to the channel router.
	SlowPathNotifier slowpath.Notifier
	// ToolWorkLedgerEntries mirrors session.tool_work_ledger_entries (0 = auto, negative disables).
	ToolWorkLedgerEntries int
	Access                grounding.ConfiguredAccessSummarizer
	ProductKnowledge      grounding.ProductKnowledgeGrounder

	// DelegationDisabled stops the pipeline from dispatching delegated subagent
	// work (agent.delegation_enabled=false). Zero-value (false) preserves the
	// historical behavior — delegation enabled — for ad-hoc callers and tests; the
	// daemon sets it from !cfg.Agent.DelegationEnabled so the user's config flag
	// actually gates dispatch instead of only advertising a capability string.
	DelegationDisabled bool

	// Sandbox: workspace root and extra allowed paths propagated to every session.
	Workspace     string
	AllowedPaths  []string
	ObsidianVault string

	// SecurityClaimCfg carries the config-derived claim authority levels
	// (from core.ClaimSecurityConfigFromConfig). The zero value is the all-zero
	// (External) config; New() substitutes DefaultClaimSecurityConfig() when the
	// caller leaves it unset, so ad-hoc callers and tests keep today's behavior.
	SecurityClaimCfg core.ClaimSecurityConfig

	// MemoryRetrieval carries the memory retrieval settings (core.MemoryConfig.RetrievalSettings). The
	// zero value means the defaults, so ad-hoc callers and tests get the standard turn budget.
	MemoryRetrieval core.MemoryRetrievalSettings

	// LessonRecall carries the lesson block settings of operator turns (core.MemoryConfig.CorrectionCapture).
	// The zero value is off: RecallTokens 0 shows no lessons.
	LessonRecall core.CorrectionCaptureSettings

	// TurnEnvelopes sizes each kind of turn envelope ([turn_envelopes]). The zero value means the defaults.
	TurnEnvelopes core.TurnEnvelopesConfig

	// HistoryRehydrationMessages bounds how many recent persisted session messages are
	// reloaded on context rebuild. Zero means core.DefaultSessionHistoryRehydrationMessages.
	HistoryRehydrationMessages int

	// Optional lifecycle policy. Nil means use package defaults so tests and
	// ad-hoc callers keep the historical behavior unless they opt in.
	CheckpointPolicy *turnsettings.CheckpointPolicy
}

// New creates the unified pipeline.
func New(deps PipelineDeps) *Pipeline {
	bgw := deps.BGWorker
	if bgw == nil {
		bgw = core.NewBackgroundWorker(16)
	}
	cp := turnsettings.CheckpointPolicy{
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
	memRetrieval := deps.MemoryRetrieval
	if memRetrieval == (core.MemoryRetrievalSettings{}) {
		memRetrieval = core.DefaultMemoryRetrievalSettings()
	}
	botCmds := botcmd.NewBotCommandHandler(deps.LLM, deps.Store)
	// Give /status the embedder so it can report the active tier (semantic vs
	// n-gram fallback) instead of hiding a silently-degraded embedder.
	botCmds.SetEmbeddings(deps.Embeddings)
	if inv, ok := deps.Pruner.(ToolInventory); ok {
		botCmds.SetToolNames(inv.ToolNames)
	}
	p := &Pipeline{
		store:        deps.Store,
		llmSvc:       deps.LLM,
		balanceProbe: balanceProbeFor(deps.LLM),
		injection:    deps.Injection,
		retriever:    deps.Retriever,
		skills:       deps.Skills,
		executor:     deps.Executor,
		ingestor:     deps.Ingestor,
		refiner:      deps.Refiner,
		streamer:     deps.Streamer,
		pruner:       deps.Pruner,
		guards:       guards.NewSource(deps.Guards),
		bgWorker:     bgw,
		inflight:     inflight.NewTrackers(),
		classifiers:  classify.NewSet(deps.Embeddings),
		errBus:       deps.ErrBus,
		dashboard:    deps.Dashboard,
		slowPath:     slowpath.NewInformer(deps.SlowPathNotifier),
		grounding: grounding.Seams{
			ConfiguredAccess: deps.Access,
			ProductKnowledge: deps.ProductKnowledge,
		},
		botCmds: botCmds,
		roots: pathroots.Roots{
			Workspace:     deps.Workspace,
			CurrentRoot:   currentRoot,
			AllowedPaths:  deps.AllowedPaths,
			ObsidianVault: deps.ObsidianVault,
		},
		settings: turnsettings.Settings{
			ToolWorkLedgerEntries: deps.ToolWorkLedgerEntries,
			DelegationDisabled:    deps.DelegationDisabled,
			Checkpoint:            cp,
			SecurityClaim:         secClaimCfg,
			TurnEnvelopes:         deps.TurnEnvelopes,
			MemoryBudget: tasksynth.RetrievalBudget{
				Tokens:                 memRetrieval.TurnBudgetTokens,
				ComplexFactor:          memRetrieval.ComplexBudgetFactor,
				LongConversationFactor: memRetrieval.LongConversationBudgetFactor,
				LongConversationTurns:  memRetrieval.LongConversationTurns,
			},
			LessonRecall:               deps.LessonRecall,
			ActiveContextBudget:        memRetrieval.ActiveContextBudgetTokens,
			HistoryRehydrationMessages: deps.HistoryRehydrationMessages,
		},
	}
	p.settings.InitLock()
	return p
}

// TurnCanceller exposes the run-cancellation registry so a co-located surface (the listen session's
// barge-in) can cancel a turn this pipeline has in flight by its id. It is the SAME registry Run
// registers into, so a Cancel here stops the exact context that turn runs under.
func (p *Pipeline) TurnCanceller() *inflight.TurnCanceller {
	return p.inflight.Canceller
}

func (p *Pipeline) guardsForPreset(preset guards.GuardSetPreset) *guards.GuardChain {
	return p.guards.For(preset)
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

// SetAgencyChat wires the operator's agency chat commands (/accept, /reject). It is set after
// New so PipelineDeps stays narrow (capability boundary Rule 5.2). Without it the commands say
// they cannot be answered from chat.
func (p *Pipeline) SetAgencyChat(c botcmd.AgencyChat) {
	if p.botCmds != nil {
		p.botCmds.SetAgencyChat(c)
	}
}

// InFlightTurns returns snapshots of every currently active (pending or running)
// turn tracked by the pipeline, used by shutdown drain logging and the CLI
// `roboticus daemon inflight` command (KOP-397).
func (p *Pipeline) InFlightTurns() []*inflight.Task {
	if p == nil || p.inflight.Tasks == nil {
		return nil
	}
	return p.inflight.Tasks.Active()
}
