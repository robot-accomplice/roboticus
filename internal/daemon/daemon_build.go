package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/api"
	"roboticus/internal/api/routes"
	"roboticus/internal/browser"
	"roboticus/internal/browserruntime"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/localruntimeview"
	"roboticus/internal/mailruntime"
	"roboticus/internal/mcp"
	"roboticus/internal/pipeline"
	"roboticus/internal/productknowledge"
)

// ── Phase 8: Channel adapters ───────────────────────────────────────────────
func (b *daemonBuilder) phaseChannels() {
	dq := channel.NewDeliveryQueue(b.store)

	// Recover stranded in-flight deliveries from previous unclean shutdown.
	if recovered, err := b.store.ExecContext(context.Background(),
		`UPDATE delivery_queue SET status = 'pending', next_retry_at = datetime('now', '+30 seconds') WHERE status = 'in_flight'`); err != nil {
		log.Warn().Err(err).Msg("delivery queue: failed to recover stranded in-flight messages")
	} else if n, _ := recovered.RowsAffected(); n > 0 {
		log.Warn().Int64("recovered", n).Msg("delivery queue: recovered stranded in-flight messages")
	}

	b.router = channel.NewRouter(dq)

	// Register channel adapters from config + keystore.
	// All tokens come from keystore — no env var fallback.
	telegramToken := resolveChannelToken("", channel.DefaultTelegramTokenKeystoreName, b.ks)
	if telegramToken != "" {
		// Discover allowed chat IDs from existing Telegram sessions in the DB,
		// augmented with any explicitly configured in rich config.
		allowedChatIDs := discoverTelegramChatIDs(b.store)
		pollTimeout := 5
		if b.cfg.Channels.Telegram != nil {
			allowedChatIDs = append(allowedChatIDs, b.cfg.Channels.Telegram.AllowedChatIDs...)
			if b.cfg.Channels.Telegram.PollTimeoutSeconds > 0 {
				pollTimeout = b.cfg.Channels.Telegram.PollTimeoutSeconds
			}
		}
		webhookSecret := ""
		if b.cfg.Channels.Telegram != nil {
			webhookSecret = b.cfg.Channels.Telegram.WebhookSecret
		}
		tgCfg := channel.TelegramConfig{
			Token:          telegramToken,
			PollTimeout:    pollTimeout,
			AllowedChatIDs: allowedChatIDs,
			DenyOnEmpty:    b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
			WebhookSecret:  webhookSecret,
		}
		tgAdapter := channel.NewTelegramAdapter(tgCfg)
		b.telegramWebhook = tgAdapter
		// Clear any stale webhook so getUpdates polling works.
		if err := tgAdapter.DeleteWebhook(context.Background()); err != nil {
			log.Warn().Err(err).Msg("telegram: failed to delete webhook")
		}
		b.router.Register(tgAdapter)
		log.Info().Msg("telegram adapter registered (polling mode)")
	}
	if b.cfg.Channels.WhatsApp != nil && b.cfg.Channels.WhatsApp.Enabled {
		waCfg := channel.WhatsAppConfig{
			Token:                 resolveChannelToken("", channel.DefaultWhatsAppTokenKeystoreName, b.ks),
			PhoneNumberID:         b.cfg.Channels.WhatsApp.PhoneNumberID,
			VerifyToken:           b.cfg.Channels.WhatsApp.VerifyToken,
			AppSecret:             b.cfg.Channels.WhatsApp.AppSecret,
			AllowedNumbers:        b.cfg.Channels.WhatsApp.AllowedNumbers,
			DenyOnEmpty:           b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
			AllowUnsignedWebhooks: b.cfg.Channels.WhatsApp.AllowUnsignedWebhooks,
		}
		b.whatsAppWebhook = channel.NewWhatsAppAdapter(waCfg)
	}
	// Discord/Signal/Matrix were fully implemented and tested but CONSTRUCTED NOWHERE since the
	// first commit: config enabled them, the boot display called them "active", and no message
	// could ever flow. Wiring them here is what makes the operator's setting true.
	//
	// Each mirrors the Telegram shape: resolve the secret from the KEYSTORE (never config, never
	// env), inherit the deny-on-empty-allowlist posture so an unconfigured allowlist fails CLOSED
	// rather than admitting everyone, and register on the router -- the only thing that can
	// actually carry a message.
	if b.cfg.Channels.Discord != nil && b.cfg.Channels.Discord.Enabled {
		token := resolveChannelToken("", channel.DefaultDiscordTokenKeystoreName, b.ks)
		if token == "" {
			log.Warn().Str("keystore_name", channel.DefaultDiscordTokenKeystoreName).
				Msg("discord enabled but no bot token in the keystore: adapter NOT registered")
		} else {
			b.router.Register(channel.NewDiscordAdapter(channel.DiscordConfig{
				Token:           token,
				AllowedGuildIDs: b.cfg.Channels.Discord.AllowedGuildIDs,
				DenyOnEmpty:     b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
				// The gateway IS the receive path (Recv drains a buffer only ConnectGateway
				// fills), so enabling discord means enabling it. The adapter keeps the flag for a
				// send-only bot; core exposes no such knob, and inventing one for a need nobody
				// has asked for would be speculative config surface.
				GatewayEnabled: true,
			}))
			log.Info().Msg("discord adapter registered")
		}
	}
	if b.cfg.Channels.Signal != nil && b.cfg.Channels.Signal.Enabled {
		// Signal carries no bot token: it talks to a local signal-cli JSON-RPC daemon, so the
		// daemon URL is the whole connection. Without it there is nothing to talk to.
		if strings.TrimSpace(b.cfg.Channels.Signal.DaemonURL) == "" {
			log.Warn().Msg("signal enabled but channels.signal.daemon_url is empty (signal-cli JSON-RPC endpoint): adapter NOT registered")
		} else {
			b.router.Register(channel.NewSignalAdapter(channel.SignalConfig{
				PhoneNumber:    b.cfg.Channels.Signal.PhoneNumber,
				DaemonURL:      b.cfg.Channels.Signal.DaemonURL,
				AllowedNumbers: b.cfg.Channels.Signal.AllowedNumbers,
				DenyOnEmpty:    b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
			}))
			log.Info().Msg("signal adapter registered")
		}
	}
	if b.cfg.Matrix.Enabled {
		// resolveChannelToken's first argument is an ENV VAR NAME, not a token: matrix carries
		// access_token_env for exactly that. The inline access_token stays as the last resort so
		// an existing config keeps working (it is a secret in a config file, which is why config
		// is now written 0600).
		token := resolveChannelToken(b.cfg.Matrix.AccessTokenEnv, channel.DefaultMatrixTokenKeystoreName, b.ks)
		if token == "" {
			token = strings.TrimSpace(b.cfg.Matrix.AccessToken)
		}
		if token == "" {
			log.Warn().Str("keystore_name", channel.DefaultMatrixTokenKeystoreName).
				Msg("matrix enabled but no access token (keystore, access_token_env, or access_token): adapter NOT registered")
		} else {
			matrixAdapter, err := channel.NewMatrixAdapter(channel.MatrixConfig{
				HomeserverURL: b.cfg.Matrix.HomeserverURL,
				AccessToken:   token,
				DeviceID:      b.cfg.Matrix.DeviceID,
				AllowedRooms:  b.cfg.Matrix.AllowedRooms,
				AutoJoin:      b.cfg.Matrix.AutoJoin,
				E2EEEnabled:   b.cfg.Matrix.E2EEEnabled,
				SyncTimeoutMs: b.cfg.Matrix.SyncTimeoutSeconds * 1000,
			})
			if err != nil {
				log.Warn().Err(err).Msg("matrix adapter construction failed: NOT registered")
			} else {
				b.router.Register(matrixAdapter)
				log.Info().Msg("matrix adapter registered")
			}
		}
	}
	if b.cfg.A2A.Enabled {
		// A2A is the agent-to-agent peer channel: it mints its own X25519 keypair and needs no
		// external secret or endpoint, so unlike the others there is nothing that can be missing.
		a2aAdapter, err := channel.NewA2AAdapter(channel.A2AConfig{
			MaxMessageSize:   b.cfg.A2A.MaxMessageSize,
			SessionTimeout:   b.cfg.A2A.SessionTimeoutSeconds,
			RateLimitPerPeer: b.cfg.A2A.RateLimitPerPeer,
			NonceTTL:         b.cfg.A2A.NonceTTLSeconds,
		})
		if err != nil {
			log.Warn().Err(err).Msg("a2a adapter construction failed: NOT registered")
		} else {
			b.router.Register(a2aAdapter)
			log.Info().Msg("a2a adapter registered")
		}
	}
	if b.cfg.Channels.Email != nil && b.cfg.Channels.Email.Enabled {
		emailCfg, err := mailruntime.ConfigFromCore(b.cfg.Channels.Email, b.cfg.Security.Filesystem.DenyOnEmptyAllowlist, b.ks)
		if err != nil {
			log.Warn().Err(err).Msg("email adapter skipped")
		} else {
			emailAdapter := channel.NewEmailAdapterFromMailConfig(emailCfg)
			// Durable outbound dedup. Nil store leaves it off rather than half-on: a ledger that
			// cannot record anything would answer "not a duplicate" to everything, which is the
			// current behaviour wearing the name of a fix.
			if outbox := db.NewMailOutbox(b.store); outbox != nil {
				emailAdapter.SetSendLedger(outbox)
			}
			b.router.Register(emailAdapter)
			log.Info().Msg("email adapter registered")
		}
	}

	// "Active" means REGISTERED ON THE ROUTER, not merely enabled in config.
	//
	// This list used to be rebuilt from the config flags, so a channel the operator enabled was
	// reported active even when no adapter for it was ever constructed — discord, signal, matrix
	// and a2a have never been wired. The contradiction was printed in adjacent lines: "active:
	// telegram, discord, signal" directly above "adapters registered: 1". The router is the only
	// thing that knows what can actually carry a message, so ask it.
	//
	// web and whatsapp are listed separately because they are served by the HTTP/webhook surface
	// rather than a router adapter — genuinely reachable, just not through this registry. The
	// distinction matters: whatsapp is CONSTRUCTED (b.whatsAppWebhook) and can deliver, whereas
	// discord/signal/matrix/a2a are constructed nowhere and cannot.
	activeChannels := []string{"web"}
	if b.whatsAppWebhook != nil {
		activeChannels = append(activeChannels, "whatsapp")
	}
	for name := range b.router.Adapters() {
		activeChannels = append(activeChannels, name)
	}
	sort.Strings(activeChannels)

	// Name the gap out loud rather than leaving the operator to infer it from a channel that
	// silently never delivers: enabled-but-unwired is a configuration that cannot work.
	var enabledButUnwired []string
	for name, enabled := range map[string]bool{
		"discord": b.cfg.Channels.Discord != nil && b.cfg.Channels.Discord.Enabled,
		"signal":  b.cfg.Channels.Signal != nil && b.cfg.Channels.Signal.Enabled,
		"matrix":  b.cfg.Matrix.Enabled,
		"a2a":     b.cfg.A2A.Enabled,
	} {
		if enabled {
			if _, registered := b.router.Adapters()[name]; !registered {
				enabledButUnwired = append(enabledButUnwired, name)
			}
		}
	}
	sort.Strings(enabledButUnwired)

	bootStep(8, bootSteps, "Channel adapters ready")
	bootDetail("active", strings.Join(activeChannels, ", "))
	if len(enabledButUnwired) > 0 {
		bootDetail("enabled but NOT wired (will not deliver)", strings.Join(enabledButUnwired, ", "))
		log.Warn().Strs("channels", enabledButUnwired).
			Msg("these channels are enabled in config but have no adapter wired: they cannot send or receive")
	}
	b.wireChatAdmission()
	log.Info().Int("adapters", len(b.router.Adapters())).Msg("[startup 8/12] channel adapters registered")
}

// wireChatAdmission installs the live /admit gate on EVERY registered adapter that supports it.
//
// F18 shipped for Telegram alone (#340): the checker was set inline in the Telegram block, and
// Discord, Signal and Matrix -- registered in this same function, immediately after -- got only
// their static config allowlists. An operator on those channels had to hand-edit config and restart,
// which is the workflow F18 was built to eliminate. Nothing about the backing store was
// Telegram-specific; RBACRepository.IsChatAdmitted has always been channel-parameterized.
//
// It iterates rather than naming channels because naming them is how three of four were missed. The
// registration blocks share no helper despite near-identical shapes, so a per-adapter capability has
// to be added once per block and nothing notices when it is added once in total. A new adapter that
// implements ChatAdmitter is wired here the moment it reaches the router, with no edit to this
// function.
//
// Fail-CLOSED: a lookup error is treated as not-admitted, never fail-open.
func (b *daemonBuilder) wireChatAdmission() {
	if b.store == nil || b.router == nil {
		return
	}
	store := b.store
	for name, adapter := range b.router.Adapters() {
		admitter, ok := adapter.(channel.ChatAdmitter)
		if !ok {
			continue
		}
		channelName := name // the RBAC scope: an admission on one channel never admits the same id on another
		admitter.SetChatAdmissionChecker(func(scopeID string) bool {
			ok, err := db.NewRBACRepository(store).IsChatAdmitted(context.Background(), channelName, scopeID)
			return err == nil && ok
		})
	}
}

// effectiveGatedTools is the operator's gated_tools list plus the browser tools the swarm
// voted to default-gate. Currently: browser_evaluate (arbitrary in-page JavaScript, which is
// RCE-equivalent and cannot be defended by a local model against prompt injection) requires
// operator approval by default whenever the browser runtime is enabled — even if the operator
// did not list it. browser_click/type are intentionally NOT auto-gated (validated, selector-
// bound, and auto-gating them causes approval fatigue that itself degrades security); they stay
// on the authority engine plus optional gated_tools. This does NOT enable approvals: with
// approvals disabled the gate is a no-op, matching the "advise, not parent" posture.
func effectiveGatedTools(cfg *core.Config) []string {
	gated := append([]string(nil), cfg.Approvals.GatedTools...)
	if cfg.Browser.Enabled {
		name := (&agenttools.BrowserEvaluateTool{}).Name()
		if !slices.Contains(gated, name) {
			gated = append(gated, name)
		}
		warnUngatedBrowserEvaluate(cfg, name)
	}
	return gated
}

// warnUngatedBrowserEvaluate tells the operator, at boot, when the auto-gate they are relying on is
// not actually in force.
//
// The architecture data described this mitigation unconditionally -- "browser_evaluate is
// default-gated as RCE-equivalent whenever the browser runtime is enabled" -- and omitted the
// approvals.enabled precondition (#342). That data is not a README: it is the substrate the agent
// reads to answer questions about itself, so an operator asking "is browser_evaluate gated?" was
// told yes while an RCE-equivalent tool ran like any other. A doc that overstates a safety property
// on an RCE-equivalent surface is a safety defect, not a documentation one.
//
// The claims are corrected. This is the other half: the operator running the affected configuration
// should learn it from their own daemon, not from reading the source. It ADVISES and does not
// restrict -- forcing approvals on because we disapprove of the combination would be parenting, and
// the operator turned them off deliberately.
func warnUngatedBrowserEvaluate(cfg *core.Config, toolName string) {
	if cfg.Approvals.Enabled {
		return
	}
	log.Warn().
		Str("tool", toolName).
		Bool("browser_enabled", true).
		Bool("approvals_enabled", false).
		Msg("browser_evaluate runs arbitrary in-page JavaScript (RCE-equivalent) and is in the gated set, but approvals.enabled=false so gating does not block it: it will execute on request with a warning. Set approvals.enabled=true to make the gate effective, or disable the browser runtime.")
}

// ── Phase 10: Pipeline assembly ─────────────────────────────────────────────
func (b *daemonBuilder) phasePipeline() {
	// Resolve the operator-configured tool-search knobs into the agent-
	// local struct once, so the executor, streamer, and pruner adapters
	// all see the same bindings. Zero-valued fields in core.ToolSearch
	// fall back to the Rust-parity defaults.
	b.toolSearchCfg = resolveToolSearchConfig(b.cfg.ToolSearch)

	// The approval manager must be constructed before the pipeline so
	// the executor adapter can pass it into agent.LoopDeps. Previously
	// this was instantiated in Phase 11 — too late for the loop to
	// consult `ClassifyTool`, which is why blocked/gated tool lists were
	// architectural dead code (closed in v1.0.8).
	b.approvalMgr = policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:        b.cfg.Approvals.Enabled,
		Async:          b.cfg.Approvals.Async,
		GatedTools:     effectiveGatedTools(b.cfg),
		BlockedTools:   b.cfg.Approvals.BlockedTools,
		TimeoutSeconds: b.cfg.Approvals.TimeoutSeconds,
	})
	// Durably mirror the approval lifecycle to state.db (audit + cross-restart
	// observability) and reconcile any pending rows orphaned by a prior restart.
	b.wireApprovalPersistence()

	// Managed browser runtime (native web actuation). Constructed once and shared by
	// the agent's native browser_* tools (injected per turn via ToolContext) and the
	// /api/browser/* routes; api.AppState holds it and it is Stopped on shutdown.
	// Opt-in — only when the operator enables it. Construction is lazy: Start()
	// attaches to Chrome over CDP on first use, so this does not launch a browser.
	if b.cfg.Browser.Enabled {
		bcfg := b.cfg.Browser
		// CDP automation REQUIRES a dedicated --user-data-dir: launching Chrome with the default
		// profile (no user-data-dir) while the user's own Chrome is already running just opens a
		// window in that existing process and SILENTLY ignores --remote-debugging-port, so no CDP
		// endpoint ever appears ("CDP not ready"). Default to a managed profile UNDER THE AGENT'S
		// WORKSPACE — the browser is the agent acting AS its operator, so its browsing identity and
		// persistent login sessions belong with the agent's other workspace state. An operator-set
		// profile_dir is respected (must be distinct from a running Chrome).
		if strings.TrimSpace(bcfg.ProfileDir) == "" {
			base := strings.TrimSpace(b.cfg.Agent.Workspace)
			if base == "" {
				base = filepath.Dir(b.opts.ConfigPath)
			}
			bcfg.ProfileDir = filepath.Join(base, "browser-profile")
		}
		b.browser = browser.NewBrowser(browserruntime.ConfigFromCore(bcfg, b.cfg.SandboxApplier()))
	}

	b.eventBus = api.NewEventBus(256)
	productKnowledgeSvc, productKnowledgeErr := productknowledge.NewServiceFromCandidates(
		productknowledge.CandidateRoots(filepath.Join(core.ConfigDir(), "product-knowledge")),
	)
	if productKnowledgeErr != nil {
		log.Warn().Err(productKnowledgeErr).Msg("product knowledge source unavailable")
	} else {
		log.Info().Str("root", productKnowledgeSvc.Root()).Msg("product knowledge source loaded")
		b.tools.Register(agenttools.NewProductKnowledgeTool(productKnowledgeSvc))
	}

	// Upgrade skill activation from lexical-only to embedding-semantic: the
	// matcher was built in phase 7 before the embedder existed (phase 9), so the
	// embedder is injected here, where both are ready. A nil embedClient leaves
	// the matcher on its lexical-only path (graceful degradation).
	if b.skillMatcher != nil && b.embedClient != nil {
		b.skillMatcher.SetEmbedder(&skillRelevanceEmbedder{ec: b.embedClient})
	}

	// Per-session HMAC trust-boundary key registry, SHARED by the executor + stream
	// adapters so a session signs its prompt with ONE key across turns (the pipeline
	// builds a fresh *session.Session each turn, so without this the key regenerated
	// per turn and the signed prompt prefix's byte-0 digest varied → the KV cache never
	// reused). Evicted when a session is archived so the key dies at the session boundary.
	boundaryKeyReg := newBoundaryKeyRegistry()
	b.store.OnSessionArchived(func(_ context.Context, sessionID string) { boundaryKeyReg.evict(sessionID) })

	b.pipe = pipeline.New(pipeline.PipelineDeps{
		Store:                 b.store,
		LLM:                   b.llmSvc,
		SlowPathNotifier:      slowPathRouterNotifier{router: b.router},
		ToolWorkLedgerEntries: b.cfg.Session.ToolWorkLedgerEntries,
		Injection:             &injectionAdapter{det: b.injection},
		Retriever:             &retrieverAdapter{r: b.retriever, intent: pipeline.NewSemanticIntentClassifier(b.embedClient)},
		Skills:                &skillAdapter{matcher: b.skillMatcher, tools: b.tools, store: b.store},
		Executor: &executorAdapter{
			llmSvc:                   b.llmSvc,
			store:                    b.store,
			tools:                    b.tools,
			policy:                   b.policyEngine,
			approvals:                b.approvalMgr,
			injection:                b.injection,
			memMgr:                   b.memMgr,
			embedClient:              b.embedClient,
			toolSearchCfg:            b.toolSearchCfg,
			promptConfig:             b.basePromptCfg,
			budgetCfg:                &b.cfg.ContextBudget,
			bundledChatCtxSize:       resolveChatTuning(b.cfg).CtxSize,
			cacheCfg:                 &b.cfg.Cache,
			useDigest:                b.cfg.Compaction.UseDigest,
			maxTurnDuration:          time.Duration(b.cfg.Agent.AutonomyMaxTurnDurationSecs) * time.Second,
			maxReactTurns:            b.cfg.Agent.AutonomyMaxReactTurns,
			maxTurnContinuations:     b.cfg.Agent.AutonomyMaxTurnContinuations,
			toolResultContextBytes:   b.cfg.Agent.ToolResultContextBytes,
			overflowParker:           newScratchpadOverflowParker(b.store),
			router:                   b.router,
			threatCautionCeiling:     core.ClaimSecurityConfigFromConfig(b.cfg).ThreatCautionCeiling,
			receiptRetentionMaxCount: b.cfg.Browser.ReceiptRetentionMaxCount,
			toolRecorder:             &toolCallRecorderAdapter{store: b.store},
			skillNames:               b.skillInv.Names,
			littleLamb:               buildConstrainedCaller(b.cfg),
			boundaryKeys:             boundaryKeyReg,
			browser:                  b.browser,
			identity:                 identityResolverForConfig(b.cfg, b.ks),
		},
		Ingestor: &ingestorAdapter{m: b.memMgr},
		Refiner:  &nicknameAdapter{llm: b.llmSvc, store: b.store},
		Streamer: &streamAdapter{
			bundledChatCtxSize: resolveChatTuning(b.cfg).CtxSize,
			llmSvc:             b.llmSvc,
			store:              b.store,
			tools:              b.tools,
			embedClient:        b.embedClient,
			toolSearchCfg:      b.toolSearchCfg,
			promptConfig:       b.basePromptCfg,
			budgetCfg:          &b.cfg.ContextBudget,
			cacheCfg:           &b.cfg.Cache,
			useDigest:          b.cfg.Compaction.UseDigest,
			skillNames:         b.skillInv.Names,
			boundaryKeys:       boundaryKeyReg,
		},
		Pruner: &prunerAdapter{
			tools:         b.tools,
			embedClient:   b.embedClient,
			toolSearchCfg: b.toolSearchCfg,
		},
		Capabilities: &capabilitySummaryAdapter{
			store:      b.store,
			tools:      b.tools,
			promptBase: b.basePromptCfg,
			skillNames: b.skillInv.Names,
			access:     pipeline.ConfiguredAccessFromConfig(b.cfg),
		},
		Access: &capabilitySummaryAdapter{
			access: pipeline.ConfiguredAccessFromConfig(b.cfg),
		},
		BGWorker:         b.bgWorker,
		Embeddings:       b.embedClient,
		ErrBus:           b.errBus,
		Dashboard:        b.eventBus,
		Workspace:        b.cfg.Agent.Workspace,
		AllowedPaths:     b.cfg.Security.AllowedPaths,
		ObsidianVault:    b.cfg.Obsidian.VaultPath,
		SecurityClaimCfg: core.ClaimSecurityConfigFromConfig(b.cfg),
		CheckpointPolicy: &pipeline.CheckpointPolicy{
			Enabled:       b.cfg.Context.CheckpointEnabled,
			IntervalTurns: b.cfg.Context.CheckpointIntervalTurns,
		},
		DelegationDisabled:      !b.cfg.Agent.DelegationEnabled,
		GroundingJudgeEnabled:   b.cfg.Agent.GroundingJudgeEnabled,
		GroundingJudgeModel:     b.cfg.Agent.GroundingJudgeModel,
		GroundingJudgeTimeoutMs: b.cfg.Agent.GroundingJudgeTimeoutMs,
	})

	bootStep(10, bootSteps, "Pipeline assembled")
	log.Info().Msg("[startup 10/12] pipeline assembled")
}

// ── Phase 11: Hippocampus + support services ────────────────────────────────
func (b *daemonBuilder) phaseSupport() error {
	// Sync hippocampus schema registry.
	hippo := db.NewHippocampusRegistry(b.store)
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

	// MCP connection manager. Spawned stdio servers are confined per the
	// configured sandbox policy (no-op when sandboxing is disabled).
	b.mcpMgr = mcp.NewConnectionManager(mcp.WithSandbox(b.cfg.SandboxApplier()))
	pluginRegistry, err := buildPluginRegistry(b.cfg)
	if err != nil {
		return err
	}
	b.pluginRegistry = pluginRegistry
	if b.pluginRegistry != nil {
		agenttools.RegisterPluginTools(b.tools, b.pluginRegistry)
	}

	b.inboundDeduper = db.NewInboundReceiptRepository(b.store)
	b.appState = &api.AppState{
		Store:           b.store,
		Pipeline:        b.pipe,
		StreamFinalizer: b.pipe, // *Pipeline satisfies both Runner and StreamFinalizer
		LLM:             b.llmSvc,
		Embeddings:      b.embedClient,
		Config:          b.cfg,
		ConfigPath:      b.opts.ConfigPath,
		Keystore:        b.ks,
		EventBus:        b.eventBus,
		Approvals:       b.approvalMgr,
		Tools:           b.tools,
		MCP:             b.mcpMgr,
		Plugins:         b.pluginRegistry,
		Browser:         b.browser,
		TelegramWebhook: b.telegramWebhook,
		WhatsAppWebhook: b.whatsAppWebhook,
		InboundMessages: b.inboundDeduper,
		// The webhook routes cannot know who a sender IS: the allowlist, the trusted/operator ids and
		// the RBAC bindings live in the daemon's config and store. They used to hardcode
		// `SenderInAllowlist: true` -- granting allowlist authority with NO allowlist check -- and never
		// set PreResolvedPrincipal, so the per-role tool policy was inert on that path. This is the same
		// answer daemon_handlers.go builds for the long-poll path; sourcing both from here is what stops
		// the two drifting again. A nil daemonRef fails CLOSED (anonymous/External).
		// ONE answer to "who is this sender", shared with the approval reconciler (see claim_facts.go).
		// The routes used to hardcode `SenderInAllowlist: true`; a second builder is how that happened.
		ClaimFacts: func(ctx context.Context, platform, senderID, chatID string) routes.ClaimFacts {
			return b.daemonRef.claimFacts(ctx, platform, senderID, chatID)
		},
		ChannelTester: &channelTestSender{router: b.router, cfg: b.cfg},
		ReloadSkills: func(ctx context.Context) error {
			_, err := b.skillInv.Reload(ctx)
			return err
		},
		ApplyAgencyRuntimeConfig: func(ctx context.Context, agencyCfg core.AgencyConfig) (map[string]any, error) {
			if b.daemonRef == nil {
				return nil, errors.New("daemon runtime unavailable")
			}
			return b.daemonRef.applyAgencyRuntimeConfig(ctx, agencyCfg)
		},
		LocalRuntimeStatus: func() *localruntimeview.SidecarStatus {
			if b.daemonRef == nil {
				return nil
			}
			return &localruntimeview.SidecarStatus{
				Chat:     b.daemonRef.ChatSidecarState(),
				Embedder: b.daemonRef.EmbedderSidecarState(),
			}
		},
	}
	b.appState.LogBuf = logBuf
	// Tee the global logger into the ring buffer so the Observability live log tail
	// receives logs (the buffer implements io.Writer but nothing wrote to it before).
	core.AttachLogSink(logBuf)
	b.appState.SetEmbeddingTier(b.embedTier)
	// Reprovision: pull the local model if missing, then rebind the one shared
	// embedClient in place. Every consumer — memory ingestion/retrieval, the
	// pipeline behavioral guards, and the plugin/tool routes — holds this same
	// *EmbeddingClient, so a single Rebind activates the semantic tier everywhere
	// from the dashboard without a daemon restart and without re-pointing any
	// holder. The reported tier is updated from the same resolution so it cannot
	// drift from what the client actually runs.
	b.appState.ReprovisionEmbedder = func(ctx context.Context) (llm.EmbeddingTier, error) {
		if _, _, err := llm.EnsureEmbeddingModel(ctx, b.cfg, nil); err != nil {
			return b.appState.CurrentEmbeddingTier(), err
		}
		tier := b.embedClient.Rebind(ctx, b.cfg, 30*time.Second)
		b.appState.SetEmbeddingTier(tier)
		return tier, nil
	}
	// One shared scan cache memoizes the vault across the boot scan and later agency-config
	// rebuilds (see vaultScanCache): reconfig reuses the boot scan instead of re-walking.
	b.vaultScan = &vaultScanCache{}
	b.agencySvc = newAgencyService(b.cfg, b.store, b.embedClient, b.vaultScan)

	bootStep(11, bootSteps, "Hippocampus, approvals, events ready")
	log.Info().Msg("[startup 11/12] hippocampus, approvals, events ready")
	return nil
}
