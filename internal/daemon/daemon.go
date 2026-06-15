package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kardianos/service"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/api"
	"roboticus/internal/api/routes"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/mail"
	"roboticus/internal/mailruntime"
	"roboticus/internal/mcp"
	"roboticus/internal/pipeline"
	"roboticus/internal/plugin"
	"roboticus/internal/pluginstate"
	"roboticus/internal/proc"
	"roboticus/internal/productknowledge"
	"roboticus/internal/update"
)

// Daemon manages the lifecycle of all roboticus subsystems.
// Implements kardianos/service.Interface for cross-platform service management
// (systemd on Linux, launchd on macOS, SCM on Windows).
type Daemon struct {
	cfg             *core.Config
	configPath      string
	store           *db.Store
	llm             *llm.Service
	pipe            pipeline.Runner
	router          *channel.Router
	appState        *api.AppState
	eventBus        *api.EventBus
	bgWorker        *core.BackgroundWorker
	errBus          *core.ErrorBus
	inboundDeduper  inboundMessageClaimer
	embedClient     *llm.EmbeddingClient
	embedderSidecar atomic.Pointer[proc.Supervisor]
	memMgr          *memory.Manager
	skillInv        *skillInventory
	agencySvc       *agency.Service
	agencyRunner    pipeline.Runner
	configWatcher   *core.ConfigWatcher

	startupStart     time.Time
	runtimeCtx       context.Context
	errBusCancel     context.CancelFunc
	cancel           context.CancelFunc
	wg               sync.WaitGroup
	lifecycleMu      sync.Mutex
	agencyLoopMu     sync.Mutex
	agencyLoopCancel context.CancelFunc
	agencyLoopID     int64
	// stopping is set true at the very start of Stop(), before wg.Wait(). The
	// agency evaluation loop can be (re)started at any time by a WebSocket
	// control message (applyAgencyRuntimeConfig -> wg.Add), so the Add site
	// checks this under agencyLoopMu and Stop takes an agencyLoopMu barrier after
	// setting it — together preventing a wg.Add after wg.Wait (which panics).
	stopping atomic.Bool

	// pidFilePath is the resolved location for the v1.0.6 PID file.
	// Set in New() from cfg.Daemon.PIDFile (or the default path
	// returned by PIDFilePath). Daemon.Start writes os.Getpid() here
	// after the HTTP server is ready; Daemon.Stop removes it as the
	// last cleanup step. The PID file is what `roboticus daemon
	// stop` reads to find a running daemon without re-booting the
	// 12-step subsystem stack.
	pidFilePath string
}

// ServiceConfig returns the baseline kardianos service identity — Name,
// DisplayName, Description. This is the lookup-only config used by
// Uninstall / Control / Status, which don't need to re-specify how the
// service starts (the service manager already has the registered args
// from Install). For Install itself, see ServiceInstallConfig.
func ServiceConfig() *service.Config {
	return &service.Config{
		Name:        "roboticus",
		DisplayName: "Roboticus Agent Runtime",
		Description: "Autonomous AI agent runtime with multi-channel support.",
	}
}

type serviceConfigSnapshot struct {
	Name      string
	Arguments []string
	EnvVars   map[string]string
}

func snapshotServiceConfig(cfg *service.Config) *serviceConfigSnapshot {
	if cfg == nil {
		return nil
	}
	env := map[string]string{}
	for key, value := range cfg.EnvVars {
		env[key] = value
	}
	return &serviceConfigSnapshot{
		Name:      cfg.Name,
		Arguments: append([]string(nil), cfg.Arguments...),
		EnvVars:   env,
	}
}

// ServiceInstallConfig returns a service config that embeds the operator's
// current invocation context — the exact config file path, any active
// ROBOTICUS_* environment variables, and the operator's PATH at install
// time — so the installed service starts against the same agent runtime
// the operator just validated at install time.
//
// Why this exists: v1.0.6 audit flagged that NewServiceOnly discarded the
// loaded cfg and registered the service with only Name/Display/Description
// set. The service manager then started the binary with no arguments,
// which on macOS/Linux/Windows resolves to the default config location —
// NOT the --config the operator passed to `roboticus daemon install`. The
// operator's install intent got silently dropped, so installed services
// could pick up the wrong database, wrong agent identity, wrong workspace.
//
// Arguments: we embed `serve --config <path>` so the binary's serve path
// loads explicitly against the configured file. An empty configPath is
// accepted (falls back to default lookup) for callers that don't have one
// — but the install command always passes cmdutil.EffectiveConfigPath().
//
// Env: we snapshot three categories of environment at install time:
//  1. All ROBOTICUS_* vars (feature flags, profile, config override).
//  2. PATH — specifically called out because the v1.0.6 self-audit
//     caught that systemd/launchd services inherit a minimal PATH
//     (typically /usr/bin:/bin), NOT the operator's shell PATH. If the
//     operator had /opt/homebrew/bin (for `ollama`), $HOME/.local/bin
//     (pip installs), or a virtualenv bin dir on PATH, subprocess
//     launches from the service (Ollama, Playwright MCP via npx,
//     Python-based MCP servers) would silently fail with "not found."
//     Copying PATH at install freezes the operator's working PATH
//     into the service environment.
//  3. The installer's own HOME — so default-config resolution inside
//     the service targets the operator's home, not the service user's
//     home (on macOS launchd that's often a system account). This is
//     belt-and-suspenders alongside the explicit --config path, for
//     any code path that reads $HOME directly (tilde expansion in
//     user-edited paths, etc.).
//
// We intentionally DON'T copy everything in os.Environ() — dragging the
// operator's shell-local aliases, OAuth tokens, and unrelated env into a
// long-running service would be a leak vector. The three whitelists above
// cover observed footguns; if a new env becomes load-bearing for the
// agent, add it here with a note explaining why.
func ServiceInstallConfig(_ *core.Config, configPath string) *service.Config {
	cfg := ServiceConfig()
	args := []string{"serve"}
	if strings.TrimSpace(configPath) != "" {
		args = append(args, "--config", configPath)
	}
	cfg.Arguments = args

	envVars := map[string]string{}

	// Category 1: ROBOTICUS_* overrides.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ROBOTICUS_") {
			continue
		}
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		envVars[kv[:i]] = kv[i+1:]
	}

	// Category 2: PATH. The service manager's default PATH is too
	// minimal for the MCP/subprocess ecosystem to work. We capture
	// the operator's install-time PATH verbatim.
	if p := os.Getenv("PATH"); p != "" {
		envVars["PATH"] = p
	}

	// Category 3: HOME. Belt-and-suspenders for any code path that
	// expands ~ after the fact.
	if h := os.Getenv("HOME"); h != "" {
		envVars["HOME"] = h
	}

	if len(envVars) > 0 {
		cfg.EnvVars = envVars
	}
	return cfg
}

// New creates a daemon with all subsystems wired together.
// Initialization follows Rust's 12-step bootstrap sequence with structured
// phase logging for each major subsystem.
func New(cfg *core.Config, opts BootOptions) (*Daemon, error) {
	startupStart := time.Now()
	const steps = 12

	// Initialize theme from CLI flags before any output.
	initBootTheme(opts)

	// Suppress structured logging during boot so the styled boot steps
	// are not interleaved with JSON/console log lines (Rust parity:
	// enable_stderr_logging() is called only after "Ready").
	prevLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.Disabled)
	defer zerolog.SetGlobalLevel(prevLevel)

	printBanner()

	// ── Phase 1: Configuration ───────────────────────────────────────────
	bootStep(1, steps, "Loading configuration")
	bootDetail("agent", cfg.Agent.Name)
	bootDetail("workspace", cfg.Agent.Workspace)

	// ── Phase 2: Database ────────────────────────────────────────────────
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		return nil, fmt.Errorf("daemon: open database: %w", err)
	}
	bootStep(2, steps, "Database initialized")
	if cfg.Database.Path == ":memory:" {
		bootDetail("mode", "in-memory (ephemeral)")
	} else {
		bootDetail("path", cfg.Database.Path)
		bootDetail("mode", "WAL (persistent)")
	}
	log.Info().Str("path", cfg.Database.Path).Msg("[startup 2/12] database initialized")

	// ── Phase 3: Wallet verification (Rust parity) ──────────────────────
	if err := verifyWalletConnectivity(context.Background(), cfg); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("daemon: wallet verification: %w", err)
	}
	bootStep(3, steps, "Wallet service ready")
	bootDetail("chain", fmt.Sprintf("chain_id=%d", cfg.Wallet.ChainID))
	bootDetail("rpc", cfg.Wallet.RPCURL)
	log.Info().Str("endpoint", cfg.Wallet.RPCURL).Msg("[startup 3/12] wallet service verified")

	// ── Phase 4: LLM service ────────────────────────────────────────────
	// Build LLM service config from validated core.Config.
	var providers []llm.Provider
	for name, pc := range cfg.Providers {
		providers = append(providers, llm.Provider{
			Name:             name,
			URL:              pc.URL,
			Format:           llm.APIFormat(pc.Format),
			APIKeyRef:        pc.APIKeyRef,
			ChatPath:         pc.ChatPath,
			EmbeddingPath:    pc.EmbeddingPath,
			EmbeddingModel:   pc.EmbeddingModel,
			IsLocal:          pc.IsLocal,
			CostPerInputTok:  pc.CostPerInputToken,
			CostPerOutputTok: pc.CostPerOutputToken,
			AuthHeader:       pc.AuthHeader,
			ExtraHeaders:     pc.ExtraHeaders,
			TPMLimit:         pc.TPMLimit,
			RPMLimit:         pc.RPMLimit,
			TimeoutSecs:      pc.TimeoutSecs,
			Behavior: llm.ProviderBehavior{
				RequireReasoningContentForToolCalls: pc.Behavior.RequiresReasoningContentForToolCalls(),
				RejectImageContent:                  pc.Behavior.RejectsImageContent(),
				RejectRequiredToolChoice:            pc.Behavior.RejectsRequiredToolChoice(),
			},
		})
	}
	bgWorker := core.NewBackgroundWorker(32)

	// Centralized error bus — all subsystems report errors here instead of
	// silently discarding them. Subscribers log, count, and surface errors.
	errBusCtx, errBusCancel := context.WithCancel(context.Background())
	logSub := &core.LogSubscriber{}
	metricSub := core.NewMetricSubscriber()
	ringBufSub := core.NewRingBufferSubscriber(1000)
	errBus := core.NewErrorBus(errBusCtx, 256, logSub, metricSub, ringBufSub)
	// errBusCancel stored in Daemon struct for shutdown ordering.
	daemonReady := false
	defer func() {
		if daemonReady {
			return
		}
		errBusCancel()
		_ = store.Close()
	}()

	// Open keystore early so LLM providers can resolve API keys from it.
	ks, ksErr := core.OpenKeystoreMachineForConfig(cfg)
	if ksErr != nil {
		log.Warn().Err(ksErr).Msg("keystore: failed to open, provider key management unavailable")
	}

	// Wire keystore into LLM key resolution.
	// NewClient handles the resolution cascade (explicit ref → conventional
	// name → env var); this closure is just the keystore lookup layer.
	if ks != nil && ks.IsUnlocked() {
		llm.KeyResolver = func(keystoreKey string) string {
			return ks.GetOrEmpty(keystoreKey)
		}
	}

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: providers,
		Primary:   cfg.Models.Primary,
		Fallbacks: cfg.Models.Fallback,
		Policies:  llm.EffectiveModelPolicies(context.Background(), store, cfg.Models.Policy),
		Router: llm.RouterConfig{
			CostAware:             cfg.Models.Routing.CostAware,
			LocalFirst:            cfg.Models.Routing.LocalFirst,
			AccuracyFloor:         cfg.Models.Routing.AccuracyFloor,
			AccuracyMinObs:        cfg.Models.Routing.AccuracyMinObs,
			PerProviderTimeoutSec: cfg.Models.Routing.PerProviderTimeoutSecs,
			LatencyBudgetFraction: cfg.Models.Routing.LatencyBudgetFraction,
		},
		RoleEligibility: func() map[string]llm.RoleEligibility {
			out := make(map[string]llm.RoleEligibility, len(cfg.Models.RoleEligibility))
			for model, eligibility := range cfg.Models.RoleEligibility {
				out[model] = llm.RoleEligibility{
					Orchestrator: eligibility.Orchestrator,
					Subagent:     eligibility.Subagent,
					Reason:       eligibility.Reason,
				}
			}
			return out
		}(),
		BGWorker:      bgWorker,
		ErrBus:        errBus,
		ToolBlocklist: cfg.Models.ToolBlocklist,
		ToolAllowlist: cfg.Models.ToolAllowlist,
		Multimodal:    cfg.Multimodal,
	}, store)
	if err != nil {
		return nil, fmt.Errorf("daemon: init LLM: %w", err)
	}

	// Warm-start quality and latency trackers from DB history.
	llmSvc.SeedStartup(context.Background(), store)
	bootStep(4, steps, "LLM service ready")
	bootDetail("primary", cfg.Models.Primary)
	if len(cfg.Models.Fallback) > 0 {
		bootDetail("fallbacks", strings.Join(cfg.Models.Fallback, ", "))
	} else {
		bootDetail("fallbacks", "none")
	}
	log.Info().Str("primary", cfg.Models.Primary).Int("providers", len(providers)).Msg("[startup 4/12] LLM service ready")

	// ── Phase 5: Identity + Tools ───────────────────────────────────────
	injection := agent.NewInjectionDetector()
	tools := agent.NewToolRegistry()

	// Register builtin tools (matching Rust's tool_registry setup).
	// Execution tools.
	tools.Register(&agenttools.EchoTool{})
	tools.Register(&agenttools.BashTool{})

	// Filesystem tools.
	tools.Register(&agenttools.ReadFileTool{})
	tools.Register(&agenttools.WriteFileTool{})
	if cfg.Obsidian.Enabled && strings.TrimSpace(cfg.Obsidian.VaultPath) != "" {
		tools.Register(&agenttools.ObsidianWriteTool{VaultPath: cfg.Obsidian.VaultPath})
	}
	tools.Register(&agenttools.EditFileTool{})
	tools.Register(&agenttools.ListDirectoryTool{})
	tools.Register(&agenttools.SearchFilesTool{})
	tools.Register(&agenttools.GlobFilesTool{})
	tools.Register(&agenttools.ProjectInventoryTool{})

	// Scheduling.
	tools.Register(&agenttools.CronTool{})

	// Introspection tools.
	tools.Register(&agenttools.RuntimeContextTool{})
	tools.Register(&agenttools.MemoryStatsTool{})
	introspection := agenttools.NewIntrospectionTool(cfg.Agent.Name, "0.1.0", tools.Names)
	tools.Register(introspection)
	tools.Register(agenttools.NewIntrospectionAliasTool("introspection", introspection))
	tools.Register(&agenttools.RequestToolsTool{})

	// Memory tools.
	tools.Register(agenttools.NewMemoryRecallTool(store))
	tools.Register(agenttools.NewGraphQueryTool(store))
	tools.Register(agenttools.NewWorkflowSearchTool(store))
	tools.Register(agenttools.NewPolicyIngestTool(store, cfg.Agent.Name))

	// Channel and subagent introspection.
	tools.Register(&agenttools.ChannelHealthTool{})
	// Read-only inbox summarize — only when IMAP email is configured. Uses the
	// same config resolution as the email channel adapter (ConfigFromCore), and
	// fetches with BODY.PEEK so summarizing never marks the user's mail seen.
	if cfg.Channels.Email != nil && cfg.Channels.Email.Enabled {
		if emailCfg, err := mailruntime.ConfigFromCore(cfg.Channels.Email, cfg.Security.Filesystem.DenyOnEmptyAllowlist, ks); err == nil && emailCfg.IMAPHost != "" {
			tools.Register(&agenttools.EmailInboxTool{Reader: mail.NewService(emailCfg)})
		}
	}
	tools.Register(&agenttools.SubagentStatusTool{})
	tools.Register(&agenttools.SubagentRosterTool{})
	tools.Register(&agenttools.AvailableSkillsTool{})
	tools.Register(agenttools.NewComposeSkillTool(core.SkillsDir(cfg)))
	tools.Register(&agenttools.ComposeSubagentTool{})
	tools.Register(&agenttools.OrchestrateSubagentsTool{})
	tools.Register(&agenttools.TaskStatusTool{})
	tools.Register(&agenttools.ListOpenTasksTool{})
	tools.Register(&agenttools.RetryTaskTool{})

	// Data tools (hippocampus).
	tools.Register(&agenttools.CreateTableTool{})
	tools.Register(&agenttools.QueryTableTool{})
	tools.Register(&agenttools.InsertRowTool{})
	tools.Register(&agenttools.AlterTableTool{})
	tools.Register(&agenttools.DropTableTool{})

	registerWebTools(tools, cfg.WebTools)

	bootStep(5, steps, "Identity resolved")
	bootDetail("name", cfg.Agent.Name)
	bootDetail("id", cfg.Agent.ID)
	bootDetail("tools", fmt.Sprintf("%d registered", len(tools.Names())))
	log.Info().Int("count", len(tools.Names())).Strs("tools", tools.Names()).Msg("[startup 5/12] identity resolved, tools registered")

	// ── Phase 6: Policy + Memory ────────────────────────────────────────
	policyCfg := policy.DefaultConfig()
	policyCfg.MaxTransferCents = int64(cfg.Treasury.PerPaymentCap * 100)
	policyCfg.RateLimitPerMinute = 30
	policyCfg.WorkspaceOnly = cfg.Security.IsWorkspaceConfined()
	policyCfg.AllowedPaths = cfg.Security.AllowedPaths
	policyEngine := policy.NewEngine(policyCfg)
	memMgr := memory.NewManager(memory.Config{
		TotalTokenBudget: 2048,
		Budgets: memory.TierBudget{
			Working:      cfg.Memory.WorkingBudget / 100.0,
			Episodic:     cfg.Memory.EpisodicBudget / 100.0,
			Semantic:     cfg.Memory.SemanticBudget / 100.0,
			Procedural:   cfg.Memory.ProceduralBudget / 100.0,
			Relationship: cfg.Memory.RelationshipBudget / 100.0,
		},
	}, store)
	retrievalCfg := memory.DefaultRetrievalConfig()
	retrievalCfg.HybridWeight = cfg.Memory.HybridWeightOverride
	retrievalCfg.EpisodicHalfLife = cfg.Memory.DecayHalfLifeDays
	retrievalCfg.Reranker.MinScore = cfg.Memory.RerankerMinScore
	retrievalCfg.Reranker.AuthorityBoost = cfg.Memory.RerankerAuthorityBoost
	retrievalCfg.Reranker.RecencyPenalty = cfg.Memory.RerankerRecencyPenalty
	retrievalCfg.Reranker.CollapseSpread = cfg.Memory.RerankerCollapseSpread
	retrievalCfg.LLMReranker.Enabled = cfg.Memory.LLMRerankerEnabled
	retrievalCfg.LLMReranker.MinCandidates = cfg.Memory.LLMRerankerMinCandidates
	retrievalCfg.LLMReranker.MaxCandidates = cfg.Memory.LLMRerankerMaxCandidates
	retrievalCfg.LLMReranker.KeepTop = cfg.Memory.LLMRerankerKeepTop
	retrievalCfg.LLMReranker.Model = strings.TrimSpace(cfg.Memory.LLMRerankerModel)
	retriever := memory.NewRetriever(retrievalCfg, memory.TierBudget{
		Working:      cfg.Memory.WorkingBudget / 100.0,
		Episodic:     cfg.Memory.EpisodicBudget / 100.0,
		Semantic:     cfg.Memory.SemanticBudget / 100.0,
		Procedural:   cfg.Memory.ProceduralBudget / 100.0,
		Relationship: cfg.Memory.RelationshipBudget / 100.0,
	}, store)
	bootStep(6, steps, "Policy engine + memory management ready")
	log.Info().Msg("[startup 6/12] policy engine + memory management ready")

	// ── Phase 7: Skills ─────────────────────────────────────────────────
	// Load skills through the live runtime inventory. File artifacts remain the
	// executable source of truth; DB rows provide governance and metadata.
	skillLoader := skills.NewLoader()
	skillMatcher := skills.NewMatcher(nil)
	skillInv := newSkillInventory(cfg, store, skillLoader, skillMatcher)
	loadedSkills, err := skillInv.Reload(context.Background())
	if err != nil {
		return nil, fmt.Errorf("skill inventory reload: %w", err)
	}

	// Load personality files from workspace.
	osCfg, err := core.LoadOsConfig(cfg.Agent.Workspace, "OS.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load OS personality, using defaults")
		osCfg = core.DefaultOsConfig()
	}
	fwCfg, err := core.LoadFirmwareConfig(cfg.Agent.Workspace, "FIRMWARE.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load firmware, using defaults")
		fwCfg = core.DefaultFirmwareConfig()
	}

	// Load optional OPERATOR.toml and DIRECTIVES.toml.
	opCfg, err := core.LoadOperatorConfig(cfg.Agent.Workspace, "OPERATOR.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load operator config")
		opCfg = core.DefaultOperatorConfig()
	}
	dirCfg, err := core.LoadDirectivesConfig(cfg.Agent.Workspace, "DIRECTIVES.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load directives config")
		dirCfg = core.DefaultDirectivesConfig()
	}

	// Build shared prompt config with personality and workspace context.
	var skillNames []string
	for _, s := range loadedSkills {
		skillNames = append(skillNames, s.Name())
	}
	// Per-process random HMAC trust-boundary secret. Wrapped and verified within
	// the same run, so it needs no cross-restart stability — and randomness keeps
	// it unforgeable (the old identity-derived key was attacker-recomputable).
	boundaryKey, err := newBoundarySecret()
	if err != nil {
		return nil, err
	}

	basePromptCfg := agent.PromptConfig{
		AgentName:   cfg.Agent.Name,
		Firmware:    core.FormatFirmwareRules(fwCfg),
		Personality: core.FormatOsPersonality(osCfg),
		Operator:    core.FormatOperatorContext(opCfg),
		Directives:  core.FormatDirectives(dirCfg),
		Workspace:   cfg.Agent.Workspace,
		Skills:      skillNames,
		Model:       cfg.Models.Primary,
		ToolNames:   tools.Names(),
		ToolDescs:   tools.NamesWithDescriptions(),
		BoundaryKey: boundaryKey,
	}
	if len(loadedSkills) > 0 {
		bootStep(7, steps, "Skills loaded")
		if cfg.Skills.Directory != "" {
			bootDetail("dir", cfg.Skills.Directory)
		}
		bootDetail("count", fmt.Sprintf("%d", len(loadedSkills)))
	} else if cfg.Skills.Directory != "" {
		bootStepWarn(7, steps, fmt.Sprintf("Skills directory not found: %s", cfg.Skills.Directory))
	} else {
		bootStep(7, steps, "Skills (none configured)")
	}
	log.Info().
		Str("agent", cfg.Agent.Name).
		Int("skills", len(loadedSkills)).
		Bool("has_firmware", basePromptCfg.Firmware != "").
		Bool("has_personality", basePromptCfg.Personality != "").
		Bool("has_operator", basePromptCfg.Operator != "").
		Bool("has_directives", basePromptCfg.Directives != "").
		Msg("[startup 7/12] skills loaded, personality configured")

	// ── Phase 8: Channel adapters ───────────────────────────────────────
	dq := channel.NewDeliveryQueue(store)

	// Recover stranded in-flight deliveries from previous unclean shutdown.
	if recovered, err := store.ExecContext(context.Background(),
		`UPDATE delivery_queue SET status = 'pending', next_retry_at = datetime('now', '+30 seconds') WHERE status = 'in_flight'`); err == nil {
		if n, _ := recovered.RowsAffected(); n > 0 {
			log.Warn().Int64("recovered", n).Msg("delivery queue: recovered stranded in-flight messages")
		}
	}

	router := channel.NewRouter(dq)
	var telegramWebhook interface {
		ProcessWebhookBatch(data []byte) ([]channel.InboundMessage, error)
		ValidateWebhookSecret(secret string) bool
	}
	var whatsAppWebhook interface {
		ProcessWebhookBatch(data []byte) ([]channel.InboundMessage, error)
		VerifyWebhook(mode, token, challenge string) (string, bool)
		ValidateWebhookSignature(body []byte, signature string) bool
	}

	// Register channel adapters from config + keystore.
	// All tokens come from keystore — no env var fallback.
	telegramToken := resolveChannelToken("", "telegram_bot_token", ks)
	if telegramToken != "" {
		// Discover allowed chat IDs from existing Telegram sessions in the DB,
		// augmented with any explicitly configured in rich config.
		allowedChatIDs := discoverTelegramChatIDs(store)
		pollTimeout := 5
		if cfg.Channels.Telegram != nil {
			allowedChatIDs = append(allowedChatIDs, cfg.Channels.Telegram.AllowedChatIDs...)
			if cfg.Channels.Telegram.PollTimeoutSeconds > 0 {
				pollTimeout = cfg.Channels.Telegram.PollTimeoutSeconds
			}
		}
		webhookSecret := ""
		if cfg.Channels.Telegram != nil {
			webhookSecret = cfg.Channels.Telegram.WebhookSecret
		}
		tgCfg := channel.TelegramConfig{
			Token:          telegramToken,
			PollTimeout:    pollTimeout,
			AllowedChatIDs: allowedChatIDs,
			DenyOnEmpty:    cfg.Security.Filesystem.DenyOnEmptyAllowlist,
			WebhookSecret:  webhookSecret,
		}
		tgAdapter := channel.NewTelegramAdapter(tgCfg)
		telegramWebhook = tgAdapter
		// Clear any stale webhook so getUpdates polling works.
		if err := tgAdapter.DeleteWebhook(context.Background()); err != nil {
			log.Warn().Err(err).Msg("telegram: failed to delete webhook")
		}
		router.Register(tgAdapter)
		log.Info().Msg("telegram adapter registered (polling mode)")
	}
	if cfg.Channels.WhatsApp != nil && cfg.Channels.WhatsApp.Enabled {
		waCfg := channel.WhatsAppConfig{
			Token:                 resolveChannelToken("", "whatsapp_api_token", ks),
			PhoneNumberID:         cfg.Channels.WhatsApp.PhoneNumberID,
			VerifyToken:           cfg.Channels.WhatsApp.VerifyToken,
			AppSecret:             cfg.Channels.WhatsApp.AppSecret,
			AllowedNumbers:        cfg.Channels.WhatsApp.AllowedNumbers,
			DenyOnEmpty:           cfg.Security.Filesystem.DenyOnEmptyAllowlist,
			AllowUnsignedWebhooks: cfg.Channels.WhatsApp.AllowUnsignedWebhooks,
		}
		whatsAppWebhook = channel.NewWhatsAppAdapter(waCfg)
	}
	if cfg.Channels.Email != nil && cfg.Channels.Email.Enabled {
		emailCfg, err := mailruntime.ConfigFromCore(cfg.Channels.Email, cfg.Security.Filesystem.DenyOnEmptyAllowlist, ks)
		if err != nil {
			log.Warn().Err(err).Msg("email adapter skipped")
		} else {
			router.Register(channel.NewEmailAdapterFromMailConfig(emailCfg))
			log.Info().Msg("email adapter registered")
		}
	}

	// Build channel list for display (Rust parity: serve.rs channels vec).
	activeChannels := []string{"web"}
	if telegramToken != "" {
		activeChannels = append(activeChannels, "telegram")
	}
	if cfg.Channels.WhatsApp != nil && cfg.Channels.WhatsApp.Enabled {
		activeChannels = append(activeChannels, "whatsapp")
	}
	if cfg.Channels.Discord != nil && cfg.Channels.Discord.Enabled {
		activeChannels = append(activeChannels, "discord")
	}
	if cfg.Channels.Signal != nil && cfg.Channels.Signal.Enabled {
		activeChannels = append(activeChannels, "signal")
	}
	if cfg.Matrix.Enabled {
		activeChannels = append(activeChannels, "matrix")
	}
	if cfg.Channels.Email != nil && cfg.Channels.Email.Enabled {
		activeChannels = append(activeChannels, "email")
	}
	if cfg.A2A.Enabled {
		activeChannels = append(activeChannels, "a2a")
	}
	bootStep(8, steps, "Channel adapters ready")
	bootDetail("active", strings.Join(activeChannels, ", "))
	log.Info().Int("adapters", len(router.Adapters())).Msg("[startup 8/12] channel adapters registered")

	// ── Phase 9: Embeddings ─────────────────────────────────────────────
	// Resolve, construct, and (for a local provider) reachability-probe the
	// embedder in one place so the wired client and the tier reported by
	// /status cannot drift. Selection is local-first: the offline, key-free
	// embedder is preferred over a cloud one. A local embedder that is
	// unreachable (or whose model is not pulled) honestly falls back to the
	// n-gram floor instead of claiming semantic strength.
	// 30s tolerates Ollama's cold model-load: the first /api/embed loads the
	// model into memory and can exceed a few seconds, so a tight probe would
	// falsely boot to the n-gram floor even with a working embedder.
	embedClient, embedTier := llm.BuildEmbedder(context.Background(), cfg, 30*time.Second)
	if embedTier.Mode == llm.EmbedModeProvider {
		log.Info().Str("provider", embedTier.Provider).Str("model", embedTier.Model).Msg("embedding client configured")
	} else {
		// Hard-warn at boot: behavioral correction is running at lexical-floor
		// strength, which the tier surfaces report as degraded. This is loud on
		// purpose so an operator notices instead of silently shipping weak guards.
		log.Warn().Str("detail", embedTier.Detail).Msg("embedder on n-gram fallback — behavioral correction at lexical-floor strength; run `roboticus models provision-embedder` for semantic-strength guards")
	}
	// Wire embedding client into the memory manager so that newly stored
	// episodic and semantic memories are embedded at ingestion time.
	memMgr.SetEmbeddingClient(embedClient)
	retriever.SetEmbeddingClient(embedClient)
	retriever.SetCompleter(llmSvc)
	// Wire session summary promotion: when a session is archived,
	// promote its top working memory entries to semantic memory.
	mgr := memMgr // capture for closure
	store.OnSessionArchived(func(ctx context.Context, sessionID string) {
		mgr.PromoteSessionSummary(ctx, sessionID)
	})
	bootStep(9, steps, "Embeddings configured")
	if embedTier.Mode == llm.EmbedModeProvider {
		bootDetail("provider", embedTier.Provider)
	} else {
		bootDetail("provider", "n-gram fallback (local)")
	}

	// ── Phase 10: Pipeline assembly ─────────────────────────────────────
	// Resolve the operator-configured tool-search knobs into the agent-
	// local struct once, so the executor, streamer, and pruner adapters
	// all see the same bindings. Zero-valued fields in core.ToolSearch
	// fall back to the Rust-parity defaults.
	toolSearchCfg := resolveToolSearchConfig(cfg.ToolSearch)

	// The approval manager must be constructed before the pipeline so
	// the executor adapter can pass it into agent.LoopDeps. Previously
	// this was instantiated in Phase 11 — too late for the loop to
	// consult `ClassifyTool`, which is why blocked/gated tool lists were
	// architectural dead code (closed in v1.0.8).
	approvalMgr := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:        cfg.Approvals.Enabled,
		GatedTools:     cfg.Approvals.GatedTools,
		BlockedTools:   cfg.Approvals.BlockedTools,
		TimeoutSeconds: cfg.Approvals.TimeoutSeconds,
	})

	eventBus := api.NewEventBus(256)
	productKnowledgeSvc, productKnowledgeErr := productknowledge.NewServiceFromCandidates(
		productknowledge.CandidateRoots(filepath.Join(core.ConfigDir(), "product-knowledge")),
	)
	if productKnowledgeErr != nil {
		log.Warn().Err(productKnowledgeErr).Msg("product knowledge source unavailable")
	} else {
		log.Info().Str("root", productKnowledgeSvc.Root()).Msg("product knowledge source loaded")
		tools.Register(agenttools.NewProductKnowledgeTool(productKnowledgeSvc))
	}

	pipe := pipeline.New(pipeline.PipelineDeps{
		Store:     store,
		LLM:       llmSvc,
		Injection: &injectionAdapter{det: injection},
		Retriever: &retrieverAdapter{r: retriever},
		Skills:    &skillAdapter{matcher: skillMatcher, tools: tools, store: store},
		Executor: &executorAdapter{
			llmSvc:          llmSvc,
			store:           store,
			tools:           tools,
			policy:          policyEngine,
			approvals:       approvalMgr,
			injection:       injection,
			memMgr:          memMgr,
			embedClient:     embedClient,
			toolSearchCfg:   toolSearchCfg,
			promptConfig:    basePromptCfg,
			budgetCfg:       &cfg.ContextBudget,
			cacheCfg:        &cfg.Cache,
			maxTurnDuration: time.Duration(cfg.Agent.AutonomyMaxTurnDurationSecs) * time.Second,
			toolRecorder:    &toolCallRecorderAdapter{store: store},
			skillNames:      skillInv.Names,
		},
		Ingestor: &ingestorAdapter{m: memMgr},
		Refiner:  &nicknameAdapter{llm: llmSvc, store: store},
		Streamer: &streamAdapter{
			llmSvc:        llmSvc,
			store:         store,
			tools:         tools,
			embedClient:   embedClient,
			toolSearchCfg: toolSearchCfg,
			promptConfig:  basePromptCfg,
			budgetCfg:     &cfg.ContextBudget,
			cacheCfg:      &cfg.Cache,
			skillNames:    skillInv.Names,
		},
		Pruner: &prunerAdapter{
			tools:         tools,
			embedClient:   embedClient,
			toolSearchCfg: toolSearchCfg,
		},
		Capabilities: &capabilitySummaryAdapter{
			store:      store,
			tools:      tools,
			promptBase: basePromptCfg,
			skillNames: skillInv.Names,
			access:     pipeline.ConfiguredAccessFromConfig(cfg),
		},
		Access: &capabilitySummaryAdapter{
			access: pipeline.ConfiguredAccessFromConfig(cfg),
		},
		BGWorker:      bgWorker,
		Embeddings:    embedClient,
		ErrBus:        errBus,
		Dashboard:     eventBus,
		Workspace:     cfg.Agent.Workspace,
		AllowedPaths:  cfg.Security.AllowedPaths,
		ObsidianVault: cfg.Obsidian.VaultPath,
		CheckpointPolicy: &pipeline.CheckpointPolicy{
			Enabled:       cfg.Context.CheckpointEnabled,
			IntervalTurns: cfg.Context.CheckpointIntervalTurns,
		},
		GroundingJudgeEnabled:   cfg.Agent.GroundingJudgeEnabled,
		GroundingJudgeModel:     cfg.Agent.GroundingJudgeModel,
		GroundingJudgeTimeoutMs: cfg.Agent.GroundingJudgeTimeoutMs,
	})

	bootStep(10, steps, "Pipeline assembled")
	log.Info().Msg("[startup 10/12] pipeline assembled")

	// ── Phase 11: Hippocampus + support services ────────────────────────
	// Sync hippocampus schema registry.
	hippo := db.NewHippocampusRegistry(store)
	if err := hippo.SyncBuiltinTables(context.Background()); err != nil {
		log.Warn().Err(err).Msg("hippocampus sync failed")
	}

	// approvalMgr is constructed in Phase 10 above so the executor
	// adapter can inject it into the agent loop. It is also exported via
	// /api/approvals here for the UI; both consumers share one instance.

	// Log ring buffer: captures structured logs for /api/logs endpoint.
	logBuf := api.NewLogRingBuffer(5000)
	routes.SetLogBuffer(func(n int, level string) []any {
		entries := logBuf.Tail(n, level)
		result := make([]any, len(entries))
		for i, e := range entries {
			result[i] = e
		}
		return result
	})

	// MCP connection manager.
	mcpMgr := mcp.NewConnectionManager()
	pluginRegistry, err := buildPluginRegistry(cfg)
	if err != nil {
		return nil, err
	}
	if pluginRegistry != nil {
		agenttools.RegisterPluginTools(tools, pluginRegistry)
	}

	inboundDeduper := db.NewInboundReceiptRepository(store)
	var daemonRef *Daemon
	appState := &api.AppState{
		Store:           store,
		Pipeline:        pipe,
		StreamFinalizer: pipe, // *Pipeline satisfies both Runner and StreamFinalizer
		LLM:             llmSvc,
		Embeddings:      embedClient,
		Config:          cfg,
		ConfigPath:      opts.ConfigPath,
		Keystore:        ks,
		EventBus:        eventBus,
		Approvals:       approvalMgr,
		Tools:           tools,
		MCP:             mcpMgr,
		Plugins:         pluginRegistry,
		TelegramWebhook: telegramWebhook,
		WhatsAppWebhook: whatsAppWebhook,
		InboundMessages: inboundDeduper,
		ReloadSkills: func(ctx context.Context) error {
			_, err := skillInv.Reload(ctx)
			return err
		},
		ApplyAgencyRuntimeConfig: func(ctx context.Context, agencyCfg core.AgencyConfig) (map[string]any, error) {
			if daemonRef == nil {
				return nil, errors.New("daemon runtime unavailable")
			}
			return daemonRef.applyAgencyRuntimeConfig(ctx, agencyCfg)
		},
	}
	appState.SetEmbeddingTier(embedTier)
	// Reprovision: pull the local model if missing, then rebind the one shared
	// embedClient in place. Every consumer — memory ingestion/retrieval, the
	// pipeline behavioral guards, and the plugin/tool routes — holds this same
	// *EmbeddingClient, so a single Rebind activates the semantic tier everywhere
	// from the dashboard without a daemon restart and without re-pointing any
	// holder. The reported tier is updated from the same resolution so it cannot
	// drift from what the client actually runs.
	appState.ReprovisionEmbedder = func(ctx context.Context) (llm.EmbeddingTier, error) {
		if _, _, err := llm.EnsureEmbeddingModel(ctx, cfg, nil); err != nil {
			return appState.CurrentEmbeddingTier(), err
		}
		tier := embedClient.Rebind(ctx, cfg, 30*time.Second)
		appState.SetEmbeddingTier(tier)
		return tier, nil
	}
	agencySvc := newAgencyService(cfg.Agency, store)

	bootStep(11, steps, "Hippocampus, approvals, events ready")
	log.Info().Msg("[startup 11/12] hippocampus, approvals, events ready")

	// ── Phase 11.5: Working Memory Vet ────────────────────────────────
	// Vet persisted working memory — discard stale/low-value entries,
	// retain goals and active decisions. Like waking up after sleep.
	vetCtx, vetCancel := context.WithTimeout(context.Background(), 5*time.Second)
	vetResult := memMgr.VetWorkingMemory(vetCtx, memory.DefaultVetConfig())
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

	// ── Phase 12: Complete ──────────────────────────────────────────────
	log.Info().Int64("startup_ms", time.Since(startupStart).Milliseconds()).Msg("[startup 12/12] daemon initialization complete")

	daemonReady = true
	daemonRef = &Daemon{
		cfg:            cfg,
		configPath:     opts.ConfigPath,
		store:          store,
		llm:            llmSvc,
		pipe:           pipe,
		router:         router,
		appState:       appState,
		eventBus:       eventBus,
		inboundDeduper: inboundDeduper,
		bgWorker:       bgWorker,
		errBus:         errBus,
		embedClient:    embedClient,
		memMgr:         memMgr,
		skillInv:       skillInv,
		agencySvc:      agencySvc,
		agencyRunner:   pipe,
		configWatcher:  newDaemonConfigWatcher(opts.ConfigPath, eventBus),
		startupStart:   startupStart,
		errBusCancel:   errBusCancel,
		pidFilePath:    PIDFilePath(cfg),
	}
	return daemonRef, nil
}

func newAgencyService(cfg core.AgencyConfig, store *db.Store) *agency.Service {
	return agency.NewService(
		cfg,
		db.NewAgencyRepository(store),
		agency.NewSchedulerProvider(store),
		agency.NewTaskProvider(store),
		agency.NewMemoryProvider(store),
	)
}

func registerWebTools(tools *agent.ToolRegistry, cfg core.WebToolsConfig) {
	if tools == nil {
		return
	}
	if cfg.WebSearchEnabled {
		searchURL := strings.TrimSpace(cfg.WebSearchURL)
		if !validWebSearchURL(searchURL) {
			log.Warn().
				Str("configured_url", cfg.WebSearchURL).
				Msg("web_search disabled because no valid search API/gateway is configured")
		} else if consumerSearchPageURL(searchURL) {
			log.Warn().
				Str("configured_url", cfg.WebSearchURL).
				Msg("web_search disabled because consumer search pages are not supported search APIs")
		} else {
			registerAvailableTool(tools, agenttools.NewWebSearchTool(searchURL, cfg.WebSearchAPIKey))
		}
	}
	if cfg.HTTPFetchEnabled {
		registerAvailableTool(tools, agenttools.NewHTTPFetchTool())
	}
	if cfg.GholaEnabled {
		registerAvailableTool(tools, agenttools.NewGholaTool(cfg.GholaPath))
	}
}

func registerAvailableTool(registry *agent.ToolRegistry, tool agenttools.Tool) bool {
	if registry == nil || tool == nil {
		return false
	}
	if executableTool, ok := tool.(agenttools.ExecutableBackedTool); ok {
		resolved, err := executableTool.ResolveExecutable()
		if err != nil {
			log.Warn().
				Err(err).
				Str("tool", tool.Name()).
				Msg("executable-backed tool disabled because executable is unavailable")
			return false
		}
		tool = executableTool.WithResolvedExecutable(resolved)
	}
	registry.Register(tool)
	return true
}

func validWebSearchURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	return err == nil && parsed.Scheme != "" && parsed.Host != ""
}

func consumerSearchPageURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(parsed.EscapedPath())
	if strings.Contains(host, "duckduckgo.com") && host != "api.duckduckgo.com" {
		return true
	}
	if (host == "google.com" || strings.HasSuffix(host, ".google.com")) && host != "www.googleapis.com" {
		return true
	}
	return strings.Contains(path, "/html")
}

func buildPluginRegistry(cfg *core.Config) (*plugin.Registry, error) {
	return pluginstate.BuildRegistry(cfg, true)
}

// Start implements service.Interface. Called by the OS service manager.
func (d *Daemon) Start(s service.Service) error {
	// Final boot step: HTTP server starting (Rust parity: serve.rs step 12).
	bootStep(12, 12, "HTTP server starting")
	bindAddr := fmt.Sprintf("localhost:%d", d.cfg.Server.Port)
	bootDetail("bind", bindAddr)
	bootDetail("dashboard", fmt.Sprintf("http://localhost:%d", d.cfg.Server.Port))

	// v1.0.6: surface any system warnings (config-defaults-used,
	// ambient DB creation, etc.) right before "Ready" so the
	// foreground operator sees them at the moment they're most
	// likely to act on them. The warnings are also persisted in
	// the system-warnings collector for the dashboard banner.
	if rawWarnings := core.SystemWarningsSnapshot(); len(rawWarnings) > 0 {
		views := make([]SystemWarningView, len(rawWarnings))
		for i, w := range rawWarnings {
			views[i] = SystemWarningView{Title: w.Title, Detail: w.Detail, Remedy: w.Remedy}
		}
		bootSystemWarningsBanner(views)
	}

	bootReady(time.Since(d.startupStart))

	// v1.0.6: write the PID file so `roboticus daemon stop` can find
	// us via SIGTERM without reaching for launchctl/systemctl. Failure
	// to write is logged but does not block startup — the daemon can
	// still serve requests, the operator just won't be able to use
	// the PID-file path of `daemon stop` (they can still kill -9 or
	// use the OS service manager). Surfacing the failure rather than
	// burying it is what makes operator triage tractable.
	if err := WritePIDFile(d.pidFilePath); err != nil {
		log.Warn().
			Err(err).
			Str("path", d.pidFilePath).
			Msg("could not write pid file; `roboticus daemon stop` will fall back to OS service manager (which may not work for foreground/serve invocations)")
	} else {
		log.Info().Str("path", d.pidFilePath).Int("pid", os.Getpid()).Msg("pid file written")
	}

	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.runtimeCtx = ctx

	log.Info().Str("agent", d.cfg.Agent.Name).Str("platform", service.Platform()).Int("port", d.cfg.Server.Port).Msg("roboticus starting")
	d.lifecycleMu.Lock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer d.lifecycleMu.Unlock()
		d.run(ctx)
	}()
	return nil
}

// Stop implements service.Interface. Called by the OS service manager on shutdown.
func (d *Daemon) Stop(s service.Service) error {
	log.Info().Msg("roboticus stopping")

	// Mark shutdown BEFORE anything else so late wg.Add sites (the agency
	// evaluation loop, restartable via WS control) refuse to register new
	// workers once we head toward wg.Wait().
	d.stopping.Store(true)

	// Persist working memory before shutdown — like going to sleep.
	// Must happen before context cancellation.
	if d.memMgr != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		d.memMgr.PersistWorkingMemory(shutdownCtx)
		cancel()
	}

	if d.cancel != nil {
		d.cancel()
	}

	// Startup registers subsystem goroutines asynchronously. Wait until that
	// registration path completes before waiting on the worker group; sync.WaitGroup
	// requires Add calls to finish before Wait begins.
	d.waitForStartupRegistration()

	// Barrier against the agency loop's wg.Add: after this, any in-flight
	// applyAgencyRuntimeConfig has finished its (tracked) Add, and any later one
	// observes stopping==true and skips Add — so wg.Wait below can't race a new
	// Add. Pairs with the stopping check in startAgencyEvaluationLoopLocked.
	d.agencyLoopMu.Lock()
	d.agencyLoopMu.Unlock() //nolint:staticcheck // intentional lock/unlock barrier

	// Wait for goroutines with timeout.
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Info().Msg("graceful shutdown complete")
	case <-time.After(15 * time.Second):
		log.Warn().Msg("shutdown timed out")
	}

	// Drain background worker pool.
	if d.bgWorker != nil {
		d.bgWorker.Drain(5 * time.Second)
	}

	// Close MCP server connections so their subprocess children are killed and
	// reaped. StdioTransport binds child lifetime to an explicit Close (not the
	// daemon context), so without this the children outlive the daemon. Done
	// after the worker pool drains so no in-flight turn is still using a
	// connection; each Close blocks until its child is reaped and drained.
	if d.appState != nil && d.appState.MCP != nil {
		d.appState.MCP.CloseAll()
	}

	// Drain error bus last — it processes events from all other subsystems,
	// so it must be the last to shut down.
	if d.errBus != nil {
		d.errBus.Drain(3 * time.Second)
	}

	_ = d.store.Close()

	// v1.0.6: remove PID file as the FINAL cleanup step so `roboticus
	// daemon stop` (which polls liveness via the PID file) sees a
	// clean state immediately after we exit. RemovePIDFile is
	// idempotent — missing-file is not an error — so a kill -9 that
	// bypassed Stop entirely won't cause the next graceful shutdown
	// to fail at this step.
	if d.pidFilePath != "" {
		if err := RemovePIDFile(d.pidFilePath); err != nil {
			log.Warn().Err(err).Str("path", d.pidFilePath).Msg("failed to remove pid file on shutdown; next start may report stale-pid warning")
		}
	}
	return nil
}

func (d *Daemon) waitForStartupRegistration() {
	d.lifecycleMu.Lock()
	defer d.lifecycleMu.Unlock()
}

// RunInteractive runs the daemon in the foreground (not as a service).
// Used for development or when --foreground is passed.
func (d *Daemon) RunInteractive() error {
	svc, err := service.New(d, ServiceConfig())
	if err != nil {
		return fmt.Errorf("daemon: create service: %w", err)
	}
	return svc.Run()
}

// controlStub is a minimal implementation of service.Interface used by
// the lifecycle verbs (Install, Uninstall, Control, Status) that need to
// construct a *service.Service handle without actually running the
// daemon. The kardianos library only invokes Start/Stop on the
// Interface when the binary is itself running AS the service (i.e.,
// inside `svc.Run()`), so a stub satisfying the type is sufficient for
// all external control operations.
//
// The pre-v1.0.6 path called daemon.New() (full 12-step boot) just to
// hand the resulting *Daemon to service.New(). That had two ugly
// consequences:
//  1. Every `roboticus daemon stop` printed a 12-step startup
//     sequence to the user before issuing a stop, which is the
//     opposite of operationally clear.
//  2. Under sudo, the boot opened ~/.roboticus/state.db (and other
//     files) as root, leaving them root-owned and locking subsequent
//     unprivileged invocations out.
//
// The stub eliminates both: zero subsystems initialized, zero files
// touched, zero permission side effects.
type controlStub struct{}

// Start / Stop on the stub are unreachable in practice — they would
// only fire if someone called svc.Run() on a stub-backed service,
// which the lifecycle verbs never do. Implemented as no-ops to satisfy
// the interface.
func (controlStub) Start(s service.Service) error { return nil }
func (controlStub) Stop(s service.Service) error  { return nil }

// NewServiceOnly returns a *service.Service constructed from a
// minimal stub Interface — no daemon boot, no DB open, no LLM init,
// no goroutines spawned. Used by Install / Uninstall / Control /
// Status to issue OS-service commands without paying the full
// daemon-boot cost (and without creating root-owned files in
// ~/.roboticus when run under sudo).
//
// Returns the service handle plus the *service.Config used to build
// it so callers (specifically Control on macOS) can re-derive the
// service name for direct launchctl invocations when the kardianos
// stop path returns its uninformative legacy error.
func NewServiceOnly(_ *core.Config) (service.Service, *service.Config, error) {
	cfg := ServiceConfig()
	svc, err := service.New(controlStub{}, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("service create: %w", err)
	}
	return svc, cfg, nil
}

// Install registers roboticus as an OS service with the invocation
// context embedded (config path + ROBOTICUS_* env). The service manager
// will start the binary as `roboticus serve --config <configPath>` with
// the captured env so the installed runtime honors the operator's intent
// instead of silently falling back to default config lookup.
//
// configPath should be the absolute path the operator used at install
// time — the install command layer obtains it via
// cmdutil.EffectiveConfigPath(). Passing an empty string is accepted (no
// --config arg embedded) but not recommended.
func Install(cfg *core.Config, configPath string) error {
	if err := validateServiceInstallInputs(configPath); err != nil {
		return err
	}
	installCfg := ServiceInstallConfig(cfg, configPath)
	if runtime.GOOS == "darwin" {
		plistPath, err := macOSUserLaunchAgentPath(installCfg.Name)
		if err != nil {
			return err
		}
		return installMacOSUserLaunchAgent(snapshotServiceConfig(installCfg), plistPath)
	}
	svc, err := service.New(controlStub{}, installCfg)
	if err != nil {
		return fmt.Errorf("service create: %w", err)
	}
	return svc.Install()
}

func validateServiceInstallInputs(configPath string) error {
	configPath = strings.TrimSpace(configPath)
	if configPath != "" {
		if _, err := os.Stat(configPath); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("service install config path does not exist: %s", configPath)
			}
			return fmt.Errorf("service install config path is not readable: %s: %w", configPath, err)
		}
	}
	if exe, err := os.Executable(); err == nil && isGoTestExecutable(exe) {
		return fmt.Errorf("refusing to install Go test binary as roboticus service: %s", exe)
	}
	return nil
}

func isGoTestExecutable(path string) bool {
	base := filepath.Base(path)
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

// Uninstall removes roboticus from the OS service manager.
func Uninstall(cfg *core.Config) error {
	if runtime.GOOS == "darwin" {
		return uninstallMacOSUserLaunchAgent(ServiceConfig().Name)
	}
	svc, _, err := NewServiceOnly(cfg)
	if err != nil {
		return err
	}
	return svc.Uninstall()
}

// Control dispatches start/stop/restart to the running daemon.
//
// Resolution order:
//
//  1. PID file path (DaemonConfig.PIDFile or default
//     ~/.roboticus/roboticus.pid). If the file exists and points at
//     a live process, the action is satisfied via Unix signals — no
//     sudo needed, no launchctl involved. This is the path that
//     handles `roboticus serve` foreground invocations and
//     user-mode daemons.
//
//  2. Fall back to the OS service manager (launchctl on macOS,
//     systemctl on Linux, SCM on Windows). This is the path for
//     installed system services where the daemon was bootstrapped
//     by the OS, not by `roboticus serve`.
//
// Idempotent semantics:
//   - "stop" on an already-stopped daemon → returns nil with a
//     friendly "not running" log. Operators running `roboticus
//     daemon stop` to verify clean state get exit code 0, not an
//     error.
//   - "start" on an already-running daemon → returns nil with a
//     friendly "already running" log.
func Control(cfg *core.Config, action string) error {
	switch action {
	case "stop":
		return controlStop(cfg)
	case "start":
		return controlStart(cfg)
	case "restart":
		if err := controlStop(cfg); err != nil {
			return fmt.Errorf("restart: stop phase: %w", err)
		}
		return controlStart(cfg)
	default:
		// Unknown verbs go to the OS service manager unchanged so
		// kardianos-supported actions (e.g. "pause" on Windows) keep
		// working without a Roboticus-side switch entry.
		svc, _, err := NewServiceOnly(cfg)
		if err != nil {
			return err
		}
		return service.Control(svc, action)
	}
}

// Status returns the current service status. Resolves the same way as
// Control: PID file first (covers foreground `roboticus serve` and
// user-mode daemons), OS service manager as fallback (covers system-
// installed services).
func Status(cfg *core.Config) (string, error) {
	pidPath := PIDFilePath(cfg)
	if pid, found, err := ReadPIDFile(pidPath); err == nil && found {
		if ProcessIsAlive(pid) {
			return "running", nil
		}
		// PID file exists but process is dead — stale file. Report
		// stopped so callers see clean state; the next `daemon stop`
		// or `serve` will clean up the stale file.
		return "stopped", nil
	}

	svc, _, err := NewServiceOnly(cfg)
	if err != nil {
		return "", err
	}
	status, err := svc.Status()
	if err != nil {
		// kardianos returns errors for "service not installed" — treat
		// that as "stopped" rather than propagating the error, since
		// from the operator's perspective an uninstalled service is
		// indistinguishable from a stopped one for `daemon status`.
		if errors.Is(err, service.ErrNotInstalled) {
			return "stopped", nil
		}
		return "", err
	}
	switch status {
	case service.StatusRunning:
		return "running", nil
	case service.StatusStopped:
		return "stopped", nil
	default:
		return "unknown", nil
	}
}

// Router returns the channel router for adapter registration.
func (d *Daemon) Router() *channel.Router { return d.router }

func mergeLoadedSkills(base, extra []*skills.Skill) []*skills.Skill {
	if len(extra) == 0 {
		return base
	}
	merged := append([]*skills.Skill{}, base...)
	seen := make(map[string]struct{}, len(merged))
	for _, skill := range merged {
		if skill == nil {
			continue
		}
		key := strings.TrimSpace(skill.SourcePath)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(skill.Name()))
		}
		if key != "" {
			seen[key] = struct{}{}
		}
	}
	for _, skill := range extra {
		if skill == nil {
			continue
		}
		key := strings.TrimSpace(skill.SourcePath)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(skill.Name()))
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, skill)
	}
	return merged
}
