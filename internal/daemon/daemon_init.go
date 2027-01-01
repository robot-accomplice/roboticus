package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/api"
	"roboticus/internal/browser"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
	"roboticus/internal/mcp"
	"roboticus/internal/pipeline"
	"roboticus/internal/plugin"
	"roboticus/internal/update"
)

// bootSteps is the total number of boot phases reported through bootStep —
// the denominator in the "[startup N/12]" progress sequence. Package-level so
// the phase builders (daemon_phases.go / daemon_build.go) report against the
// same total.
const bootSteps = 12

// telegramWebhookProcessor / whatsAppWebhookProcessor are the webhook surfaces
// the channel adapters expose to api.AppState. They are interfaces (not the
// concrete adapters) so that an absent adapter stays a nil interface — which is
// what the webhook routes check for — rather than a non-nil interface wrapping
// a nil pointer.
type telegramWebhookProcessor interface {
	ProcessWebhookBatch(data []byte) ([]channel.InboundMessage, error)
	ValidateWebhookSecret(secret string) bool
}

type whatsAppWebhookProcessor interface {
	ProcessWebhookBatch(data []byte) ([]channel.InboundMessage, error)
	VerifyWebhook(mode, token, challenge string) (string, bool)
	ValidateWebhookSignature(body []byte, signature string) bool
}

// daemonBuilder accumulates the subsystems constructed during New()'s 12-step
// boot sequence. Each phase* method populates fields that later phases consume;
// New() drives them in order and finish() assembles the *Daemon. Holding the
// in-progress state here (rather than as New() locals) keeps every phase small
// and lets the AppState closures capture the builder so they can reach the
// daemonRef and appState that are only finalized at the end of boot.
type daemonBuilder struct {
	cfg       *core.Config
	cfgHolder *core.ConfigHolder
	opts      BootOptions

	startupStart time.Time
	ready        bool

	store *db.Store
	// runtimeCtx/runtimeCancel are created HERE, in the builder, rather than in Start().
	// bgWorker must be rooted in the same context tree as the rest of the daemon: it is constructed
	// during phaseInfra and handed to subsystems at build time, so it cannot simply be deferred to
	// Start(), and rooting it in context.Background() left inbound turns and the mail poller
	// unreachable by d.cancel() at shutdown.
	runtimeCtx    context.Context
	runtimeCancel context.CancelFunc
	bgWorker      *core.BackgroundWorker
	errBus        *errbus.ErrorBus
	errBusCancel  context.CancelFunc
	ks            *keystore.Keystore
	llmSvc        *llm.Service
	injection     *agent.InjectionDetector
	tools         *agent.ToolRegistry
	policyEngine  *policy.Engine
	memMgr        *memory.Manager
	retriever     *memory.Retriever
	skillInv      *skillInventory
	skillMatcher  *skills.Matcher
	basePromptCfg agent.PromptConfig

	router          *channel.Router
	telegramWebhook telegramWebhookProcessor
	whatsAppWebhook whatsAppWebhookProcessor
	// calendarWired is set by registerCalendar when the CalDAV runtime was built.
	calendarWired bool

	embedClient *llm.EmbeddingClient
	embedTier   llm.EmbeddingTier

	toolSearchCfg agenttools.ToolSearchConfig
	prunerAdapter *prunerAdapter
	accessAdapter *capabilitySummaryAdapter
	// personaSurface is the persona's tool surface, resolved once at boot from the
	// kept app manifest tool scope, or else OS.toml [toolset] (KOP-419). No names
	// means no freeze is configured, and the pipeline keeps the per-turn rank.
	personaSurface personaSurface
	approvalMgr    *policy.ApprovalManager
	eventBus       *api.EventBus
	execAdapter    *executorAdapter
	pipe           *pipeline.Pipeline
	mcpMgr         *mcp.ConnectionManager
	pluginRegistry *plugin.Registry
	inboundDeduper *db.InboundReceiptRepository
	// browser is the shared managed browser runtime, constructed in phasePipeline
	// when cfg.Browser.Enabled. Consumed by the executor adapter (native browser_*
	// tools) and api.AppState (/api/browser/* routes); Stopped on shutdown. nil when
	// the browser runtime is disabled.
	browser *browser.Browser

	appState  *api.AppState
	agencySvc *agency.Service
	vaultScan *vaultScanCache
	daemonRef *Daemon
}

// New creates a daemon with all subsystems wired together.
// Initialization follows Rust's 12-step bootstrap sequence with structured
// phase logging for each major subsystem. The work is decomposed onto
// daemonBuilder phase methods; New() is the ordered orchestrator.
func New(cfg *core.Config, opts BootOptions) (*Daemon, error) {
	b := &daemonBuilder{
		cfg:          cfg,
		cfgHolder:    core.NewConfigHolder(cfg),
		opts:         opts,
		startupStart: time.Now(),
	}

	// Install the SIGUSR1 goroutine-dump handler BEFORE any boot phase, so even a
	// startup hang (the boot phases below can wedge before the service signal handling
	// exists) is diagnosable via `kill -USR1 <pid>` — the Rule-14 gap hit during the
	// 2026-06-26 startup-stall RCA.
	installDiagDumpSignal(cfg)

	// Initialize theme from CLI flags before any output.
	initBootTheme(opts)

	// Re-emit boot advisories structurally once logging is restored. Registered BEFORE the
	// suppressor so it runs AFTER it: defers unwind last-in-first-out, and flushing into a still
	// disabled logger would change nothing. Advisories raised during boot were previously written
	// into the disabled logger and lost outright, so an RCE-equivalent-tool warning and the
	// unattended-camera warning were never delivered to anyone.
	defer flushBootAdvisories()

	// Suppress structured logging during boot so the styled boot steps are not
	// interleaved with JSON/console log lines (Rust parity: enable_stderr_logging
	// is called only after "Ready"). Restored when boot returns.
	//
	// Advisories must NOT use log.Warn while this is in force; use bootAdvisory, which prints a
	// styled line the operator actually sees and queues the structured event for the flush above.
	defer core.SuppressLogging()()

	printBanner()

	b.phaseConfig()
	if err := b.phaseDatabase(); err != nil {
		return nil, err
	}
	if err := b.phaseWallet(); err != nil {
		return nil, err
	}
	b.phaseInfra()
	// Once the error bus and store exist, any early return must cancel the bus
	// context and close the store unless boot completes (ready=true). Installed
	// here — after phaseInfra — so b.errBusCancel/b.store are non-nil.
	defer func() {
		if b.ready {
			return
		}
		b.errBusCancel()
		_ = b.store.Close()
	}()

	if err := b.phaseLLM(); err != nil {
		return nil, err
	}
	if err := b.enforceDeclaredRoute(); err != nil {
		return nil, err
	}
	b.preflightPrimaryModel()
	b.activateX402()
	b.phaseTools()
	b.phasePolicyMemory()
	if err := b.phaseSkills(); err != nil {
		return nil, err
	}
	b.phaseChannels()
	b.phaseEmbeddings()
	if err := b.phasePipeline(); err != nil {
		return nil, err
	}
	if err := b.phaseSupport(); err != nil {
		return nil, err
	}
	b.phaseVetMemory()
	return b.finish()
}

// ── Phase 1: Configuration ──────────────────────────────────────────────────
func (b *daemonBuilder) phaseConfig() {
	bootStep(1, bootSteps, "Loading configuration")
	bootDetail("agent", b.cfg.Agent.Name)
	bootDetail("workspace", b.cfg.Agent.Workspace)
}

// ── Phase 2: Database ───────────────────────────────────────────────────────
func (b *daemonBuilder) phaseDatabase() error {
	store, err := db.Open(b.cfg.Database.Path)
	if err != nil {
		return fmt.Errorf("daemon: open database: %w", err)
	}
	b.store = store
	bootStep(2, bootSteps, "Database initialized")
	if b.cfg.Database.Path == ":memory:" {
		bootDetail("mode", "in-memory (ephemeral)")
	} else {
		bootDetail("path", b.cfg.Database.Path)
		bootDetail("mode", "WAL (persistent)")
	}
	log.Info().Str("path", b.cfg.Database.Path).Msg("[startup 2/12] database initialized")
	return nil
}

// ── Phase 3: Wallet verification (Rust parity) ──────────────────────────────
func (b *daemonBuilder) phaseWallet() error {
	if err := verifyWalletConnectivity(context.Background(), b.cfg); err != nil {
		// The ready-guard defer is not installed until phaseInfra, so close the
		// store directly on this early-return path.
		_ = b.store.Close()
		return fmt.Errorf("daemon: wallet verification: %w", err)
	}
	bootStep(3, bootSteps, "Wallet service ready")
	bootDetail("chain", fmt.Sprintf("chain_id=%d", b.cfg.Wallet.ChainID))
	bootDetail("rpc", b.cfg.Wallet.RPCURL)
	log.Info().Str("endpoint", b.cfg.Wallet.RPCURL).Msg("[startup 3/12] wallet service verified")
	return nil
}

// phaseInfra builds the shared background worker, the centralized error bus
// (whose cancel funds the ready-guard defer in New), and opens the keystore so
// LLM providers can resolve API keys from it. (Boot phase 4 infrastructure.)
func (b *daemonBuilder) phaseInfra() {
	// THE DEFECT THIS CLOSES: bgWorker was built with core.NewBackgroundWorker(32), which roots its
	// internal context in context.Background(). d.runtimeCtx/d.cancel were created later, in Start(),
	// so the two trees were permanently disjoint and nothing re-parented them. Every inbound chat
	// turn and the mail poller were submitted with the worker's own context, so d.cancel() at
	// shutdown could not reach them; the only signal was Drain(5s), which WAITS the full timeout
	// before cancelling. Stop() then closed the MCP connections and the store while a turn could
	// still be mid-flight. Rooting the worker in the runtime context makes d.cancel() an immediate,
	// real cancellation for that work, the same guarantee every other subsystem already has.
	b.runtimeCtx, b.runtimeCancel = context.WithCancel(context.Background())
	b.bgWorker = core.NewBackgroundWorkerWithContext(b.runtimeCtx, 32)

	// Centralized error bus — all subsystems report errors here instead of
	// silently discarding them. Subscribers log, count, and surface errors.
	errBusCtx, errBusCancel := context.WithCancel(context.Background())
	logSub := &errbus.LogSubscriber{}
	metricSub := errbus.NewMetricSubscriber()
	ringBufSub := errbus.NewRingBufferSubscriber(1000)
	b.errBus = errbus.NewErrorBus(errBusCtx, 256, logSub, metricSub, ringBufSub)
	// errBusCancel stored in Daemon struct for shutdown ordering.
	b.errBusCancel = errBusCancel

	// Open keystore early so LLM providers can resolve API keys from it.
	ks, migration, ksErr := keystore.OpenKeystoreMachineForConfigWithReport(b.cfg)
	adviseKeystoreMigration(migration)
	if ksErr != nil {
		bootAdvisory("keystore failed to open: provider key management unavailable, so API keys cannot be resolved", func() {
			log.Warn().Err(ksErr).Msg("keystore: failed to open, provider key management unavailable")
		})
	}
	b.ks = ks
}

// ── Phase 4: LLM service ────────────────────────────────────────────────────
func (b *daemonBuilder) phaseLLM() error {
	llmSvc, err := buildLLMService(b.cfg, b.store, b.ks, b.bgWorker, b.errBus)
	if err != nil {
		return err
	}
	b.llmSvc = llmSvc
	return nil
}

// activateX402 activates autonomous x402 micropayments when a wallet + RPC are
// configured. The agent signs from whatever wallet is at wallet.path — a
// user-imported (self-custody) key or the managed one — gated by the
// TreasuryPolicy and recorded to the spend ledger.
func (b *daemonBuilder) activateX402() {
	activateX402Payments(b.cfg, b.ks, b.store, b.llmSvc)
}

// ── Phase 5: Identity + Tools ───────────────────────────────────────────────
func (b *daemonBuilder) phaseTools() {
	b.injection = agent.NewInjectionDetector()
	b.tools = agent.NewToolRegistry()
	registerBuiltinTools(b.tools, b.cfg, b.store, b.ks, func() *channel.Router { return b.router })
	if getCfg, ok := b.tools.Get("get_config").(*agenttools.ConfigGetTool); ok {
		getCfg.SetConfigHolder(b.cfgHolder)
	}
	if valCfg, ok := b.tools.Get("validate_config").(*agenttools.ConfigValidateTool); ok {
		valCfg.SetConfigHolder(b.cfgHolder)
	}
	if daemonStatus, ok := b.tools.Get("get_daemon_status").(*agenttools.GetDaemonStatusTool); ok {
		daemonStatus.SetConfigHolder(b.cfgHolder)
		if b.llmSvc != nil {
			daemonStatus.SetChatHostBackendGetter(b.llmSvc.ChatHostBackend)
		}
	}
	if gcModels, ok := b.tools.Get("gc_models").(*agenttools.GCModelsTool); ok {
		gcModels.SetConfigHolder(b.cfgHolder)
	}
	if b.llmSvc != nil {
		b.tools.Register(agenttools.NewGetRoutingStatusTool(b.llmSvc))
	}
	if setCfg, ok := b.tools.Get("set_config").(*agenttools.ConfigSetTool); ok {
		setCfg.SetConfigHolder(b.cfgHolder)
		setCfg.SetAgencyApply(func(ctx context.Context, agencyCfg core.AgencyConfig) error {
			if b.daemonRef == nil {
				return nil
			}
			_, err := b.daemonRef.applyAgencyRuntimeConfig(ctx, agencyCfg)
			return err
		})
	}
}

// ── Phase 6: Policy + Memory ────────────────────────────────────────────────
func (b *daemonBuilder) phasePolicyMemory() {
	b.policyEngine, b.memMgr, b.retriever = buildPolicyAndMemory(b.cfg, b.store)
}

// ── Phase 7: Skills ─────────────────────────────────────────────────────────
func (b *daemonBuilder) phaseSkills() error {
	skillInv, skillMatcher, basePromptCfg, persona, err := buildSkillsAndPrompt(b.cfg, b.store, b.tools, b.ks)
	if err != nil {
		return err
	}
	b.skillInv, b.skillMatcher, b.basePromptCfg = skillInv, skillMatcher, basePromptCfg
	b.personaSurface = persona
	return nil
}

// ── Phase 9: Embeddings ─────────────────────────────────────────────────────
func (b *daemonBuilder) phaseEmbeddings() {
	b.embedClient, b.embedTier = buildEmbeddings(b.cfg, b.store, b.llmSvc, b.memMgr, b.retriever)
}

// ── Phase 11.5: Working Memory Vet ──────────────────────────────────────────
// Vet persisted working memory — discard stale/low-value entries, retain goals
// and active decisions. Like waking up after sleep.
func (b *daemonBuilder) phaseVetMemory() {
	vetCtx, vetCancel := context.WithTimeout(context.Background(), 5*time.Second)
	vetResult := b.memMgr.VetWorkingMemory(vetCtx, memory.DefaultVetConfig())
	vetCancel()
	if vetResult.Retained > 0 || vetResult.Discarded > 0 {
		log.Info().Int("retained", vetResult.Retained).Int("discarded", vetResult.Discarded).
			Msg("working memory vetted on startup")
	}

	// v1.0.6 self-audit P1-J: best-effort sweep of stale
	// <roboticus>.old* sidecars left behind by Windows self-updates
	// whose MoveFileExW delete-on-reboot failed (privilege revoked,
	// reboot never happened). Runs once per boot. The 24h minimum
	// age discipline protects in-flight rollback windows. Unix
	// doesn't produce these sidecars so this is a no-op there.
	update.SweepStaleUpdateSidecarsAuto()
}

// ── Phase 12: Complete ──────────────────────────────────────────────────────
// finish marks boot ready (disarming the cleanup defer) and assembles the
// *Daemon from the constructed subsystems.
func (b *daemonBuilder) finish() (*Daemon, error) {
	log.Info().Int64("startup_ms", time.Since(b.startupStart).Milliseconds()).Msg("[startup 12/12] daemon initialization complete")

	b.ready = true
	b.daemonRef = &Daemon{
		cfg:                b.cfg,
		cfgHolder:          b.cfgHolder,
		configPath:         b.opts.ConfigPath,
		store:              b.store,
		ks:                 b.ks,
		tools:              b.tools,
		llm:                b.llmSvc,
		pipe:               b.pipe,
		router:             b.router,
		appState:           b.appState,
		approvalMgr:        b.approvalMgr,
		eventBus:           b.eventBus,
		inboundDeduper:     b.inboundDeduper,
		bgWorker:           b.bgWorker,
		runtimeCtx:         b.runtimeCtx,
		cancel:             b.runtimeCancel,
		errBus:             b.errBus,
		embedClient:        b.embedClient,
		memMgr:             b.memMgr,
		retriever:          b.retriever,
		skillInv:           b.skillInv,
		agencySvc:          b.agencySvc,
		vaultScan:          b.vaultScan,
		standingBlockState: agency.NewStandingBlockTracker(),
		agencyRunner:       b.pipe,
		configWatcher: newDaemonConfigWatcher(b.opts.ConfigPath, b.eventBus, configReloadTargets{
			cfgHolder: b.cfgHolder,
			exec:      b.execAdapter,
			policy:    b.policyEngine,
			llmSvc:    b.llmSvc,
			pipe:      b.pipe,
			pruner:    b.prunerAdapter,
			access:    b.accessAdapter,
			onListenReload: func(cfg *core.Config) {
				if b.daemonRef != nil {
					b.daemonRef.reconcileListenSession(cfg)
				}
			},
		}),
		startupStart: b.startupStart,
		errBusCancel: b.errBusCancel,
		pidFilePath:  PIDFilePath(b.cfg),
	}
	if b.daemonRef.llm != nil {
		b.daemonRef.llm.SetOnAgencyCloudBudgetExceeded(b.daemonRef.autoPauseAgencyForBudget)
	}
	return b.daemonRef, nil
}

// vectorIndexSync is the retriever's vector index sync for curation, or nil without a retriever.
func (d *Daemon) vectorIndexSync() func(context.Context) {
	if d.retriever == nil {
		return nil
	}
	return d.retriever.SyncVectorIndex
}
