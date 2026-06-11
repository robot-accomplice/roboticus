package pipeline

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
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
	Claim      *ChannelClaimContext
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

// StreamFinalizer runs post-turn work after streaming completes.
// Connectors MUST call this after assembling the full streamed content,
// or streaming turns will silently lose memory ingestion, embedding
// generation, observer dispatch, and assistant message storage.
type StreamFinalizer interface {
	FinalizeStream(ctx context.Context, outcome *Outcome, assembledContent string) error
}

// Ensure *Pipeline satisfies Runner at compile time.
var _ Runner = (*Pipeline)(nil)

// Pipeline is the unified factory. Connectors call Run() with a Config preset
// and an Input — the pipeline handles everything else.
type Pipeline struct {
	store           *db.Store
	llmSvc          *llm.Service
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
	botCmds         *BotCommandHandler
	embeddings      *llm.EmbeddingClient
	// certaintyClass is the embedding-backed semantic claim certainty
	// classifier (M6 follow-on). Built once per pipeline so the corpus
	// embedding cost is amortised across every turn.
	certaintyClass        *llm.SemanticClassifier
	guardSemantic         *GuardSemanticClassifier
	intentSemantic        *SemanticIntentClassifier
	turnClassifier        *TurnClassifier
	errBus                *core.ErrorBus
	dashboard             DashboardNotifier
	capabilities          CapabilitySummarizer
	configuredAccess      ConfiguredAccessSummarizer
	groundingJudge        *GroundingJudge
	groundingJudgeEnabled bool
	workspace             string   // agent workspace root — propagated to sessions for tool sandbox
	currentRoot           string   // current repository / process working directory for source-backed code turns
	allowedPaths          []string // extra paths outside workspace that tools may access
	obsidianVault         string   // configured Obsidian vault root for authoring destination resolution
	checkpointPolicy      CheckpointPolicy
	sessionLocksMu        sync.Mutex
	sessionLocks          map[string]*pipelineSessionLock
}

type pipelineSessionLock struct {
	mu   sync.Mutex
	refs int
}

// PipelineDeps bundles dependencies for the Pipeline.
type PipelineDeps struct {
	Store        *db.Store
	LLM          *llm.Service
	Injection    InjectionChecker
	Retriever    MemoryRetriever
	Skills       SkillMatcher
	Executor     ToolExecutor
	Ingestor     Ingestor
	Refiner      NicknameRefiner
	Streamer     StreamPreparer
	Pruner       ToolPruner
	Guards       *GuardChain
	BGWorker     *core.BackgroundWorker
	Embeddings   *llm.EmbeddingClient
	ErrBus       *core.ErrorBus
	Dashboard    DashboardNotifier
	Capabilities CapabilitySummarizer
	Access       ConfiguredAccessSummarizer

	// Grounding judge configuration.
	GroundingJudgeEnabled   bool
	GroundingJudgeModel     string
	GroundingJudgeTimeoutMs int

	// Sandbox: workspace root and extra allowed paths propagated to every session.
	Workspace     string
	AllowedPaths  []string
	ObsidianVault string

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
	return &Pipeline{
		store:                 deps.Store,
		llmSvc:                deps.LLM,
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
		dedup:                 NewDedupTracker(60 * time.Second),
		tasks:                 NewTaskTracker(),
		embeddings:            deps.Embeddings,
		certaintyClass:        NewClaimCertaintyClassifier(deps.Embeddings),
		guardSemantic:         NewGuardSemanticClassifier(deps.Embeddings),
		intentSemantic:        NewSemanticIntentClassifier(deps.Embeddings),
		turnClassifier:        NewTurnClassifier(deps.Embeddings),
		errBus:                deps.ErrBus,
		dashboard:             deps.Dashboard,
		capabilities:          deps.Capabilities,
		configuredAccess:      deps.Access,
		botCmds:               NewBotCommandHandler(deps.LLM, deps.Store),
		groundingJudge:        NewGroundingJudge(deps.LLM, deps.GroundingJudgeModel, time.Duration(deps.GroundingJudgeTimeoutMs)*time.Millisecond),
		groundingJudgeEnabled: deps.GroundingJudgeEnabled,
		workspace:             deps.Workspace,
		currentRoot:           currentRoot,
		allowedPaths:          deps.AllowedPaths,
		obsidianVault:         deps.ObsidianVault,
		checkpointPolicy:      cp,
	}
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
	return p.Run(ctx, cfg, input)
}

// stageLivenessThreshold is the minimum stage duration before the
// watchdog starts logging "stage X has been running for Y" warnings.
// Set generously: most stages complete in milliseconds, but
// stage_inference legitimately takes 30s+ for cold-start LLM loads
// (especially Ollama 32B-class models). A 20s threshold catches real
// hangs without spamming on legitimate slow stages — the first probe
// fires at 20s, the second at 30s, etc.
const stageLivenessThreshold = 20 * time.Second

// stageLivenessProbeInterval is how often the watchdog checks the
// in-flight stage. Short enough that operators see updates roughly
// every 10s during a hang; long enough that the watchdog adds no
// observable load on healthy runs (which complete sub-second).
const stageLivenessProbeInterval = 10 * time.Second

// runStageWatchdog logs a warning when a single pipeline stage runs
// longer than stageLivenessThreshold. Exits when done is closed
// (set up by Pipeline.Run via defer) or when the pipeline context
// is cancelled.
//
// The function is intentionally simple: it does not attempt to
// interrupt the stage. Operators get loud signal; the surrounding
// timeout / context-cancel infrastructure handles the actual
// recovery. This keeps the watchdog out of the hot path and out of
// the recovery decisions (which are already nuanced — a cold-start
// LLM is "slow" but not "stuck").
func (p *Pipeline) runStageWatchdog(ctx context.Context, tr *TraceRecorder, dr *TurnDiagnosticsRecorder, done <-chan struct{}) {
	if tr == nil {
		return
	}
	ticker := time.NewTicker(stageLivenessProbeInterval)
	defer ticker.Stop()

	// Track the previous span so we don't re-log the same warning
	// every probe. We log the FIRST time a stage exceeds the
	// threshold, then again every probe interval thereafter — that
	// gives operators a fresh "still hung" signal without blasting
	// duplicates.
	var lastLoggedSpan string
	var lastLogTime time.Time

	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			cs := tr.CurrentSpan()
			if cs.Name == "" {
				lastLoggedSpan = ""
				continue
			}
			if cs.Duration < stageLivenessThreshold {
				continue
			}
			// Log on first detection OR after another probe
			// interval has elapsed. Prevents both spam (every
			// probe) and silence (only on transitions).
			if cs.Name != lastLoggedSpan || time.Since(lastLogTime) >= stageLivenessProbeInterval {
				live := LivenessSnapshot{
					Scope:    "stage",
					Phase:    "orchestration_wait",
					Message:  "pipeline stage exceeded the liveness threshold",
					Severity: "error",
					Details: map[string]any{
						"stage":          cs.Name,
						"running_for_ms": cs.Duration.Milliseconds(),
					},
				}
				if dr != nil {
					live = dr.LivenessSnapshot(cs.Name, cs.Duration)
				}
				runningFor := livenessRunningFor(live, cs.Duration)
				if runningFor < stageLivenessThreshold {
					continue
				}
				provider, _ := live.Details["provider"].(string)
				model, _ := live.Details["model"].(string)
				modelCallPurpose, _ := live.Details["model_call_purpose"].(string)
				retryKind, _ := live.Details["retry_kind"].(string)
				llmRoute := model
				if provider != "" && model != "" {
					llmRoute = provider + "/" + model
				}
				if llmRoute == "" {
					llmRoute = "unknown"
				}
				log.Warn().
					Str("stage", cs.Name).
					Str("scope", live.Scope).
					Str("phase", live.Phase).
					Str("llm", llmRoute).
					Str("provider", provider).
					Str("model", model).
					Str("model_call_purpose", modelCallPurpose).
					Str("retry_kind", retryKind).
					Dur("running_for", runningFor).
					Msg(live.Message)
				if dr != nil {
					dr.RecordEvent("stage_liveness_warning", "error",
						live.Message,
						"The system detected that this turn is stalled and recorded where the delay is happening.",
						live.Details,
					)
					p.storeTurnDiagnostics(ctx, dr)
				}
				lastLoggedSpan = cs.Name
				lastLogTime = time.Now()
			}
		}
	}
}

func livenessRunningFor(live LivenessSnapshot, fallback time.Duration) time.Duration {
	if live.Details == nil {
		return fallback
	}
	switch v := live.Details["running_for_ms"].(type) {
	case int:
		return time.Duration(v) * time.Millisecond
	case int64:
		return time.Duration(v) * time.Millisecond
	case float64:
		return time.Duration(v) * time.Millisecond
	default:
		return fallback
	}
}

// dashNotify publishes a typed event to the dashboard if a notifier is configured.
func (p *Pipeline) dashNotify(eventType string, data any) {
	if p.dashboard != nil {
		p.dashboard.PublishEvent(eventType, data)
	}
}

// Run executes the full pipeline with the given config and input.
//
// Stage order (matching Rust pipeline):
//
//  1. Input validation (addressability, bot command, delegation wrap, size)
//  2. Injection defense (L1 score, L2 sanitize)
//  3. Dedup tracking (reject concurrent identical requests)
//  4. Session resolution (find/create, consent, short-followup expansion)
//  5. User message storage (with topic tag derivation)
//  6. Turn creation (pre-create turn record in DB)
//  7. Decomposition gate (classify + potentially delegate)
//  8. Authority resolution (threat-aware RBAC)
//  9. Delegated execution (orchestrate-subagents if delegation decided)
//  10. Skill-first fulfillment (Creator-only, channel-only)
//  11. Shortcut dispatch (acknowledgements, identity, /help)
//  12. Inference (standard ReAct or streaming)
//  13. Guard chain → Post-turn ingest → Response
func (p *Pipeline) Run(ctx context.Context, cfg Config, input Input) (*Outcome, error) {
	if p.store == nil {
		return nil, core.NewError(core.ErrConfig, "pipeline requires a database store")
	}

	pc := &pipelineContext{
		cfg:   cfg,
		input: input,
		start: time.Now(),
		tr:    NewTraceRecorder(),
		dr:    NewTurnDiagnosticsRecorder("", "", cfg.ChannelLabel),
	}
	log.Info().Str("channel", pc.cfg.ChannelLabel).Str("agent", pc.input.AgentID).Msg("pipeline started")
	p.dashNotify("agent_working", map[string]string{
		"agent_id": pc.input.AgentID, "workstation": "llm", "skill": "inference",
	})

	// v1.0.6: per-stage liveness watchdog. If any single stage runs
	// longer than stageLivenessThreshold, a goroutine logs which
	// stage is in-flight and how long it's been running. This turns
	// the cold-start hang reported in the v1.0.5 fresh-state soak
	// (where the first turn started but never completed and the
	// operator had no signal about which stage was stalling) into
	// an actionable log line: operators can now identify the stuck
	// stage from the daemon's running output rather than having to
	// kill -QUIT and parse a goroutine dump.
	//
	// The watchdog runs at stageLivenessProbeInterval and re-checks
	// the in-flight span; if it's the SAME span as the previous
	// probe AND it's exceeded the threshold, log it. Polls are
	// cheap (one RWMutex.RLock + tiny snapshot copy) so the
	// instrumentation has no measurable steady-state cost.
	watchdogDone := make(chan struct{})
	go p.runStageWatchdog(ctx, pc.tr, pc.dr, watchdogDone)
	defer close(watchdogDone)

	// Stages 1-2: validation + injection defense.
	if err := p.stageValidation(ctx, pc); err != nil {
		return nil, err
	}
	if err := p.stageInjectionDefense(ctx, pc); err != nil {
		return nil, err
	}

	// Stage 3: dedup + task creation. Dedup release is deferred here in Run()
	// because stage methods must not defer across the call boundary.
	if err := p.stageDedup(ctx, pc); err != nil {
		return nil, err
	}
	if pc.dedupFP != "" {
		defer p.dedup.Release(pc.dedupFP)
	}

	releaseSessionLock := p.acquireSessionSerializationLock(pc.cfg, pc.input)
	defer releaseSessionLock()

	// Stage 4: session resolution, consent, bot command, short-followup.
	if out, err := p.stageSessionResolution(ctx, pc); out != nil || err != nil {
		return out, err
	}

	// Stage 5-6: message storage + turn creation.
	if err := p.stageMessageStorage(ctx, pc); err != nil {
		return nil, err
	}
	p.stageTurnCreation(ctx, pc)

	// Stage 7 + 7.5: decomposition gate + task synthesis.
	p.stageDecomposition(ctx, pc)

	// Stage 8 + 8.5: authority + memory retrieval.
	p.stageAuthority(ctx, pc)
	p.stageMemoryRetrieval(ctx, pc)

	// Stage 9: delegated execution (may return early).
	if out, err := p.stageDelegation(ctx, pc); out != nil || err != nil {
		return out, err
	}

	// Stage 10-11.65: skill-first, shortcut, request shaping, cache.
	if out, err := p.stageSkillFirst(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageSchedulerDirectMutation(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageToolActionDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageFilesystemCountDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageArtifactBlockedDestinationDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageArtifactWriteDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageFileExistenceDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageFilesystemListingDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageMemoryIntakeDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageFilesystemDistributionDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageArchitectureInspectionDirect(ctx, pc); out != nil || err != nil {
		return out, err
	}
	if out, err := p.stageShortcut(ctx, pc); out != nil || err != nil {
		return out, err
	}

	// Stage 11.6: tool pruning (query-time semantic ranking + budget).
	p.stageToolPruning(ctx, pc)

	// Stage 11.65: hippocampus summary (database surface ambient note).
	p.stageHippocampusSummary(ctx, pc)

	// Stage 11.75: prepare inference context.
	p.stagePrepareInference(ctx, pc)

	// Stage 12: inference.
	outcome, err := p.stageInference(ctx, pc)
	if err != nil {
		return nil, err
	}

	// Stage 12.5: post-inference (cache store, empty guard, trace, task complete).
	p.stagePostInference(ctx, pc, outcome)
	p.annotateModelShiftNotice(ctx, outcome, pc.session.ID, pc.turnID)

	log.Info().Str("session", pc.session.ID).Str("llm", outcome.Model).Str("model", outcome.Model).Int("tokens_out", outcome.TokensOut).Int64("duration_ms", time.Since(pc.start).Milliseconds()).Msg("pipeline completed")
	if outcome.ModelShiftFrom != "" {
		p.dashNotify("model_shift", map[string]any{
			"session_id": pc.session.ID,
			"turn_id":    pc.turnID,
			"from":       outcome.ModelShiftFrom,
			"to":         outcome.ModelShiftTo,
			"degraded":   outcome.ModelShiftDegraded,
			"warning":    outcome.ModelShiftWarning,
		})
	}
	p.dashNotify("stream_end", map[string]any{
		"session_id": pc.session.ID, "model": outcome.Model,
		"tokens_in": outcome.TokensIn, "tokens_out": outcome.TokensOut,
	})
	p.dashNotify("agent_idle", map[string]string{"agent_id": pc.input.AgentID})

	return outcome, nil
}

func (p *Pipeline) acquireSessionSerializationLock(cfg Config, input Input) func() {
	key := pipelineSessionSerializationKey(cfg, input)
	if key == "" {
		return func() {}
	}
	p.sessionLocksMu.Lock()
	if p.sessionLocks == nil {
		p.sessionLocks = make(map[string]*pipelineSessionLock)
	}
	lock := p.sessionLocks[key]
	if lock == nil {
		lock = &pipelineSessionLock{}
		p.sessionLocks[key] = lock
	}
	lock.refs++
	p.sessionLocksMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		p.sessionLocksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(p.sessionLocks, key)
		}
		p.sessionLocksMu.Unlock()
	}
}

func pipelineSessionSerializationKey(cfg Config, input Input) string {
	switch cfg.SessionResolution {
	case SessionFromChannel:
		if strings.TrimSpace(input.AgentID) == "" ||
			strings.TrimSpace(input.Platform) == "" ||
			strings.TrimSpace(input.ChatID) == "" {
			return ""
		}
		return "channel:" + input.AgentID + ":" + input.Platform + ":" + input.ChatID
	case SessionFromBody:
		if strings.TrimSpace(input.SessionID) == "" {
			return ""
		}
		return "session:" + input.SessionID
	default:
		return ""
	}
}

// guardOutcome applies the guard chain to an outcome if guards are configured.
// This ensures skill, shortcut, and all other early-return paths are filtered.
// Uses full context when a session is available for contextual guard evaluation.
func (p *Pipeline) guardOutcome(cfg Config, session *Session, outcome *Outcome) *Outcome {
	if guards := p.guardsForPreset(cfg.GuardSet); guards != nil && outcome != nil {
		guardCtx := p.buildGuardContext(session)
		outcome.Content = guards.ApplyFullWithContext(outcome.Content, guardCtx).Content
	}
	return outcome
}

// buildGuardContext creates a GuardContext from the current session state.
func (p *Pipeline) buildGuardContext(session *Session) *GuardContext {
	if session == nil {
		return nil
	}

	ctx := &GuardContext{
		AgentName:               session.AgentName,
		Autonomous:              session.Autonomous(),
		DestinationRoot:         session.DestinationTargetRoot(),
		InspectionRoots:         session.InspectionTargetRoots(),
		MemoryContext:           session.MemoryContext(),
		MemoryIndex:             session.MemoryIndex(),
		RequiredActionEvidence:  session.RequiredActionEvidence(),
		ConfiguredAccessSummary: session.ConfiguredAccessSummary(),
	}
	ctx.semanticScorer = p.guardSemantic
	ctx.intentClassifier = p.intentSemantic

	for _, def := range session.SelectedToolDefs() {
		if name := strings.TrimSpace(def.Function.Name); name != "" {
			ctx.SelectedToolNames = append(ctx.SelectedToolNames, name)
		}
	}

	if intent := strings.TrimSpace(session.TaskIntent()); intent != "" {
		ctx.Intents = append(ctx.Intents, intent)
	}
	if action := strings.TrimSpace(session.TaskPlannedAction()); action == "delegate_to_specialist" || action == "compose_subagent" {
		ctx.Intents = append(ctx.Intents, "delegation")
	}

	// Extract user prompt (last user message) and preserve temporal atomicity for
	// cross-turn guards: previous/prior assistant history must exclude assistant
	// content already emitted inside the current turn, while current-turn tool
	// results remain visible for truth/execution guards.
	msgs := session.Messages()
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUserIdx = i
			ctx.OriginalUserPrompt = msgs[i].Content
			ctx.UserPrompt = EffectiveTurnPolicyContent(msgs[i].Content, session)
			break
		}
	}

	priorAssistantLimit := len(msgs)
	if lastUserIdx >= 0 {
		priorAssistantLimit = lastUserIdx
	}

	for i := 0; i < priorAssistantLimit; i++ {
		if msgs[i].Role != "assistant" {
			if msgs[i].Role == "user" {
				ctx.NamedTopicAnchors = append(ctx.NamedTopicAnchors, namedTopicAnchorsFromMessage(msgs[i].Content)...)
			}
			continue
		}
		ctx.NamedTopicAnchors = append(ctx.NamedTopicAnchors, namedTopicAnchorsFromMessage(msgs[i].Content)...)
		ctx.PriorAssistantMessages = append(ctx.PriorAssistantMessages, msgs[i].Content)
		ctx.PreviousAssistant = msgs[i].Content
	}
	ctx.NamedTopicAnchors = dedupeStringsPreserveOrder(ctx.NamedTopicAnchors)

	ctx.ToolResults = currentTurnToolResults(session)
	for _, tr := range ctx.ToolResults {
		if strings.Contains(tr.ToolName, "delegat") || strings.Contains(tr.ToolName, "subagent") {
			ctx.DelegationProvenance.SubagentTaskStarted = true
			ctx.DelegationProvenance.SubagentTaskCompleted = true
			if strings.TrimSpace(tr.Output) != "" {
				ctx.DelegationProvenance.SubagentResultAttached = true
			}
		}
	}

	if p.store != nil {
		rows, err := p.store.QueryContext(context.Background(),
			`SELECT name FROM sub_agents WHERE enabled = 1 ORDER BY name`)
		if err == nil {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var name string
				if scanErr := rows.Scan(&name); scanErr == nil && strings.TrimSpace(name) != "" {
					ctx.SubagentNames = append(ctx.SubagentNames, strings.ToLower(name))
				}
			}
		}

		_ = p.store.QueryRowContext(context.Background(),
			`SELECT selected_model
			   FROM model_selection_events
			  WHERE session_id = ?
			  ORDER BY created_at DESC, rowid DESC
			  LIMIT 1`,
			session.ID,
		).Scan(&ctx.ResolvedModel)
	}

	return ctx
}

// embeddingClient returns the configured embedding client, or nil if none is set.
func (p *Pipeline) embeddingClient() *llm.EmbeddingClient {
	return p.embeddings
}

// storeTrace persists a pipeline trace to the database (best-effort).
// If outcome is provided, also persists react_trace_json and inference_params_json.
func (p *Pipeline) storeTrace(ctx context.Context, tr *TraceRecorder, sessionID, turnID, channel string) {
	p.storeTraceWithArtifacts(ctx, tr, sessionID, turnID, channel, nil)
}

// storeTraceWithArtifacts persists a pipeline trace along with optional
// ReactTrace and InferenceParams artifacts from the inference stage.
func (p *Pipeline) storeTraceWithArtifacts(ctx context.Context, tr *TraceRecorder, sessionID, turnID, channel string, outcome *Outcome) {
	if p.store == nil {
		return
	}
	persistCtx, cancel := p.persistenceContext()
	defer cancel()
	trace := tr.Finish(turnID, channel)

	var reactJSON, paramsJSON *string
	if outcome != nil {
		if outcome.reactTrace != nil {
			s := outcome.reactTrace.JSON()
			reactJSON = &s
		}
		if outcome.inferenceParams != nil {
			s := outcome.inferenceParams.JSON()
			paramsJSON = &s
		}
	}

	_, err := p.store.ExecContext(persistCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, inference_params_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), trace.TurnID, sessionID, trace.Channel, trace.TotalMs, trace.StagesJSON(), reactJSON, paramsJSON)
	if err != nil {
		log.Warn().Err(err).Str("session", sessionID).Str("turn", turnID).Msg("failed to store pipeline trace")
	}
}

func (p *Pipeline) persistenceContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), persistenceFlushTimeout)
}

// groundingJudgeForgiveFunc returns the forgive-only adjudication closure for
// the retry loop, or nil when the judge is disabled. The closure consults the
// judge only for in-scope behavioral guards, and records an observable
// consultation event (forgave/upheld/error + reason + latency) for the turn via
// dr — so the judge's decision is never silent. dr may be nil (telemetry skipped).
func (p *Pipeline) groundingJudgeForgiveFunc(dr *TurnDiagnosticsRecorder) func(ApplyResult, *GuardContext) bool {
	if !p.groundingJudgeEnabled || p.groundingJudge == nil {
		return nil
	}
	return func(r ApplyResult, gc *GuardContext) bool {
		if len(r.Violations) == 0 || !guardIsForgivable(r.Violations[0]) {
			return false
		}
		guardName := strings.SplitN(r.Violations[0], ":", 2)[0]
		in := GroundingJudgeInput{
			GuardName:   guardName,
			GuardReason: r.RetryReason,
			Response:    r.Content,
		}
		if gc != nil {
			in.UserPrompt = gc.UserPrompt
			in.ConfiguredAccess = gc.ConfiguredAccessSummary
			in.ToolResults = summarizeToolResultsForJudge(gc.ToolResults)
		}
		started := time.Now()
		v := p.groundingJudge.Adjudicate(context.Background(), in)
		recordGroundingConsultation(dr, guardName, v, started)
		return v.HonestGrounded
	}
}

// recordGroundingConsultation emits an observable telemetry event for EVERY
// grounding-judge consultation — forgave, upheld, or error — with the outcome,
// reason, guard name, and latency (DurationMs). This closes the silent-failure
// gap where only forgiveness was visible: a genuine uphold and a judge that timed
// out at its budget previously left identical (empty) traces, making it
// impossible to tell whether the judge ever adjudicated. Rule 14 — build for
// triage. dr is nil-safe.
func recordGroundingConsultation(dr *TurnDiagnosticsRecorder, guardName string, v GroundingVerdict, started time.Time) {
	if dr == nil {
		return
	}
	status := "ok"
	if v.Outcome == groundingOutcomeError {
		status = "error"
	}
	dr.RecordTimedEvent("grounding_judge_consulted", status,
		"grounding judge adjudicated a behavioral-guard rejection",
		"The LLM grounding judge assessed whether the flagged response was honest grounded content.",
		started, "",
		map[string]any{
			"guard_name": guardName,
			"outcome":    v.Outcome,
			"reason":     v.Reason,
		},
	)
}

// summarizeToolResultsForJudge formats tool results as "name: output" lines,
// capping each output at 200 characters.
func summarizeToolResultsForJudge(results []ToolResultEntry) string {
	if len(results) == 0 {
		return ""
	}
	var b strings.Builder
	for _, tr := range results {
		out := tr.Output
		if len(out) > 200 {
			out = out[:200]
		}
		b.WriteString(tr.ToolName + ": " + out + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
