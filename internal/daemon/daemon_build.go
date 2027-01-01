package daemon

import (
	"context"
	"errors"
	"sort"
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
	"roboticus/internal/mcp"
	"roboticus/internal/pipeline"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/turnsettings"
)

// ── Phase 8: Channel adapters ───────────────────────────────────────────────
//
// Registration is table-driven (channelRegistrars in daemon_build_channels.go):
// the enabled-but-unwired report is DERIVED from the same table that does the
// wiring, so a channel cannot be registered without the boot report knowing
// whether it can deliver.
func (b *daemonBuilder) phaseChannels() {
	b.router = channel.NewRouter(channel.NewDeliveryQueue(b.store))
	b.recoverStrandedDeliveries()

	// Name the gap out loud rather than leaving the operator to infer it from a channel that
	// silently never delivers: enabled-but-unwired is a configuration that cannot work.
	b.warnTelegramTokenWithoutFlag()

	var enabledButUnwired []string
	for _, reg := range channelRegistrars {
		if !reg.enabled(b.cfg) {
			continue
		}
		if !reg.register(b) {
			enabledButUnwired = append(enabledButUnwired, reg.name)
		}
	}
	sort.Strings(enabledButUnwired)

	b.reportChannelStatus(enabledButUnwired)
	b.wireChatAdmission()
	log.Info().Int("adapters", len(b.router.Adapters())).Msg("[startup 8/12] channel adapters registered")
}

// wireChatAdmission installs the live /admit gate on EVERY registered adapter that supports it.
//
// F18 shipped for Telegram alone (KOP-106 (#340)): the checker was set inline in the Telegram block, and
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

// ── Phase 10: Pipeline assembly ─────────────────────────────────────────────
func (b *daemonBuilder) phasePipeline() error {
	// Resolve the operator-configured tool-search knobs into the agent-
	// local struct once, so the executor, streamer, and pruner adapters
	// all see the same bindings. Zero-valued fields in core.ToolSearch
	// fall back to the Rust-parity defaults.
	b.toolSearchCfg = resolveToolSearchConfig(b.cfg.ToolSearch)
	// KOP-419: a manifest tool scope narrows the catalog band to the persona's tools.
	b.toolSearchCfg.CatalogScope = b.personaSurface.scope

	// The approval manager must be constructed before the pipeline so
	// the executor adapter can pass it into agent.LoopDeps. Previously
	// this was instantiated in Phase 11 — too late for the loop to
	// consult `ClassifyTool`, which is why blocked/gated tool lists were
	// architectural dead code (closed in v1.0.8).
	b.approvalMgr = policy.NewApprovalManager(approvalsConfig(b.cfg))
	// Boot coherence advisory: an always-on mic that can trigger a camera capture with no human.
	warnUnattendedCameraCapture(b.cfg)
	warnPopulatedButDisabledSections(b.cfg)
	warnUntrustedTaintOff(b.cfg)
	warnUnsupportedConfigKeys(b.opts.ConfigPath)
	// Durably mirror the approval lifecycle to state.db (audit + cross-restart
	// observability) and reconcile any pending rows orphaned by a prior restart.
	b.wireApprovalPersistence()
	b.wireApprovalNotices()

	// Managed browser runtime (native web actuation). Constructed once and shared by
	// the agent's native browser_* tools (injected per turn via ToolContext) and the
	// /api/browser/* routes; api.AppState holds it and it is Stopped on shutdown.
	// Opt-in — only when the operator enables it. Construction is lazy: Start()
	// attaches to Chrome over CDP on first use, so this does not launch a browser.
	if b.cfg.Browser.Enabled {
		bcfg := b.cfg.Browser
		// One resolution, shared with the mechanic: see browserruntime.ResolveProfileDir for why
		// CDP needs a dedicated profile and why the managed default lives in the workspace. The
		// mechanic reclaims ORPHANED managed profiles, so a second copy of this rule here could
		// have it propose deleting the profile the agent is logged in with.
		bcfg.ProfileDir = browserruntime.ResolveProfileDir(*b.cfg, b.opts.ConfigPath)
		b.browser = browser.NewBrowser(browserruntime.ConfigFromCore(bcfg, b.cfg.SandboxApplier()))
	}

	b.eventBus = api.NewEventBus(256)
	productKnowledgeGrounder := b.loadProductKnowledge()

	// Upgrade skill activation from lexical-only to embedding-semantic: the
	// matcher was built in phase 7 before the embedder existed (phase 9), so the
	// embedder is injected here, where both are ready. A nil embedClient leaves
	// the matcher on its lexical-only path (graceful degradation).
	if b.skillMatcher != nil && b.embedClient != nil {
		b.skillMatcher.SetEmbedder(&skillRelevanceEmbedder{ec: b.embedClient})
	}
	registerCameraWatchTools(b.tools, b.cfg.Camera, buildCameraService(b.cfg.Camera), b.llmSvc, b.router)

	b.execAdapter = &executorAdapter{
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
		memoryBudgets:            memoryBudgetsFromConfig(b.cfg.Memory),
		bundledChatCtxSize:       resolveChatTuning(b.cfg).CtxSize,
		cacheCfg:                 &b.cfg.Cache,
		useDigest:                b.cfg.Compaction.UseDigest,
		lightTurnNoReasoning:     b.cfg.Models.LightTurnNoReasoning,
		maxTurnDuration:          time.Duration(b.cfg.Agent.AutonomyMaxTurnDurationSecs) * time.Second,
		maxReactTurns:            b.cfg.Agent.AutonomyMaxReactTurns,
		maxReadOnlyExploration:   b.cfg.Agent.MaxReadOnlyExploration,
		readOnlyHardCap:          b.cfg.Agent.ReadOnlyHardCap,
		toolResultContextTokens:  b.cfg.Agent.ToolResultContextTokens,
		parallelToolWorkers:      b.cfg.Agent.ParallelToolWorkers,
		overflowParker:           newScratchpadOverflowParker(b.store),
		router:                   b.router,
		threatCautionCeiling:     core.ClaimSecurityConfigFromConfig(b.cfg).ThreatCautionCeiling,
		receiptRetentionMaxCount: b.cfg.Browser.ReceiptRetentionMaxCount,
		listDirectoryMaxEntries:  b.cfg.Agent.ListDirectoryMaxEntries,
		readFileMaxBytes:         b.cfg.Agent.ReadFileMaxBytes,
		defaultAgentID:           b.cfg.Agent.ID,
		voiceSpeechStyle:         b.cfg.Voice.SpeechStyle,
		browserActuation:         browserActuationLabel(b.cfg.Browser),
		bashUnconfined:           bashUnconfined(b.cfg.Sandbox),
		bashExtraWritableRoots:   b.cfg.Sandbox.AllowedPaths,
		bashEnvPassthrough:       b.cfg.Sandbox.EnvPassthrough,
		protectedPaths:           b.cfg.ProtectedPaths(),
		untrustedTaintOff:        !b.cfg.Security.UntrustedTaint,
		toolRecorder:             &toolCallRecorderAdapter{store: b.store},
		skillNames:               b.skillInv.Names,
		littleLamb:               buildConstrainedCaller(b.cfg),
		browser:                  b.browser,
		identity:                 identityResolverForConfig(b.cfg, b.ks),
		subagentsCfg:             b.cfg.Subagents,
	}

	b.pipe = pipeline.New(pipeline.PipelineDeps{
		Store:                 b.store,
		LLM:                   b.llmSvc,
		SlowPathNotifier:      slowPathNotifierIfEnabled(b.cfg, b.router),
		ToolWorkLedgerEntries: b.cfg.Session.ToolWorkLedgerEntries,
		Injection:             &injectionAdapter{det: b.injection},
		Retriever:             &retrieverAdapter{r: b.retriever, intent: classify.NewSemanticIntentClassifier(b.embedClient)},
		Skills:                &skillAdapter{matcher: b.skillMatcher, tools: b.tools, store: b.store, policy: b.policyEngine, approvals: b.approvalMgr},
		Executor:              b.execAdapter,
		Ingestor:              &ingestorAdapter{m: b.memMgr},
		Refiner:               &nicknameAdapter{llm: b.llmSvc, store: b.store},
		Streamer: &streamAdapter{
			bundledChatCtxSize:   resolveChatTuning(b.cfg).CtxSize,
			lightTurnNoReasoning: b.cfg.Models.LightTurnNoReasoning,
			llmSvc:               b.llmSvc,
			store:                b.store,
			tools:                b.tools,
			embedClient:          b.embedClient,
			toolSearchCfg:        b.toolSearchCfg,
			promptConfig:         b.basePromptCfg,
			budgetCfg:            &b.cfg.ContextBudget,
			cacheCfg:             &b.cfg.Cache,
			useDigest:            b.cfg.Compaction.UseDigest,
			skillNames:           b.skillInv.Names,
		},
		Pruner: func() *prunerAdapter {
			b.prunerAdapter = &prunerAdapter{
				store:            b.store,
				tools:            b.tools,
				embedClient:      b.embedClient,
				toolSearchCfg:    b.toolSearchCfg,
				personaToolNames: b.personaSurface.names,
			}
			return b.prunerAdapter
		}(),
		Access: func() *capabilitySummaryAdapter {
			b.accessAdapter = &capabilitySummaryAdapter{access: pipeline.ConfiguredAccessFromConfig(b.cfg)}
			return b.accessAdapter
		}(),
		ProductKnowledge:           productKnowledgeGrounder,
		BGWorker:                   b.bgWorker,
		Embeddings:                 b.embedClient,
		ErrBus:                     b.errBus,
		Dashboard:                  b.eventBus,
		Workspace:                  b.cfg.Agent.Workspace,
		AllowedPaths:               b.cfg.Security.AllowedPaths,
		ObsidianVault:              b.cfg.Obsidian.VaultPath,
		SecurityClaimCfg:           core.ClaimSecurityConfigFromConfig(b.cfg),
		MemoryRetrieval:            b.cfg.Memory.RetrievalSettings(),
		HistoryRehydrationMessages: b.cfg.Sessions.EffectiveHistoryRehydrationMessages(),
		LessonRecall:               b.cfg.Memory.CorrectionCapture.Settings(),
		TurnEnvelopes:              b.cfg.TurnEnvelopes,
		CheckpointPolicy: &turnsettings.CheckpointPolicy{
			Enabled:       b.cfg.Context.CheckpointEnabled,
			IntervalTurns: b.cfg.Context.CheckpointIntervalTurns,
		},
		DelegationDisabled: !b.cfg.Agent.DelegationEnabled,
	})
	b.pipe.SetAgencyChat(b.agencyChatHooks())

	bootStep(10, bootSteps, "Pipeline assembled")
	log.Info().Msg("[startup 10/12] pipeline assembled")
	return nil
}

// ── Phase 11: Hippocampus + support services ────────────────────────────────
func (b *daemonBuilder) phaseSupport() error {
	// Sync hippocampus schema registry.
	hippo := db.NewHippocampusRegistry(b.store)
	if err := hippo.SyncBuiltinTables(context.Background()); err != nil {
		bootAdvisory("hippocampus sync failed: memory recall may be degraded", func() {
			log.Warn().Err(err).Msg("hippocampus sync failed")
		})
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
	b.mcpMgr = mcp.NewConnectionManager(mcp.WithSandbox(b.cfg.SandboxApplier()), mcp.WithEnvPassthrough(b.cfg.Sandbox.EnvPassthrough))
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
		ConfigHolder:    b.cfgHolder,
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
		InFlightTurns: func() []map[string]any {
			return b.daemonRef.inFlightTurnSummaries()
		},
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
		AnswerAgencyDecision: b.answerAgencyDecisionHook,
		LocalRuntimeStatus: func() *localruntimeview.SidecarStatus {
			if b.daemonRef == nil {
				return nil
			}
			return &localruntimeview.SidecarStatus{
				Chat:     b.daemonRef.ChatSidecarState(),
				Embedder: b.daemonRef.EmbedderSidecarState(),
				Whisper:  b.daemonRef.WhisperSidecarState(),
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

// browserActuationLabel renders the effective browser posture for the agent's own runtime-context
// surface, so it can see whether a click will EXECUTE or merely be staged.
//
// Without this the posture was discoverable only by attempting an actuation and reading the failure,
// so the agent would plan and navigate toward an action it was never able to take and spend the turn
// finding out (KOP-154 (#391)). The label is derived through browser.NormalizeMode rather than read raw, because
// an unset, typo'd or `assisted` value fail-closes to shadow: reporting the raw string would tell the
// agent it was autonomous while every click was being staged.
func browserActuationLabel(cfg core.BrowserConfig) string {
	if !cfg.Enabled {
		return ""
	}
	if browser.NormalizeMode(cfg.Mode) == browser.ModeAutonomous {
		return "autonomous (clicks, typing and uploads execute)"
	}
	return "shadow (plan-only: clicks, typing and uploads are STAGED to a receipt and never executed; " +
		"the operator must set browser.mode to \"autonomous\" to actuate)"
}
