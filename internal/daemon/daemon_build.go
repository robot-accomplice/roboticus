package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/policy"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/api"
	"kopos/internal/api/routes"
	"kopos/internal/browser"
	"kopos/internal/browserruntime"
	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/localruntimeview"
	"kopos/internal/mcp"
	"kopos/internal/pipeline"
	"kopos/internal/productknowledge"
)

// ── Phase 8: Channel adapters ───────────────────────────────────────────────
//
// Registration is table-driven (channelRegistrars in daemon_build_channels.go):
// the enabled-but-unwired report is DERIVED from the same table that does the
// wiring, so a channel cannot be registered without the boot report knowing
// whether it can deliver.
func (b *daemonBuilder) phaseChannels() {
	// ORDER IS LOAD-BEARING, and it was inverted between v1.6.0 and here. The queue's
	// constructor reads delivery_queue and consumes one attempt for every row still
	// marked in_flight, which is the ONLY bound on a send that crashes mid-flight
	// (channel/delivery.go recoverFromStore). recoverStrandedDeliveries rewrites those
	// rows to pending. Run it first and the marker is gone before the reader looks, so
	// attempts are never consumed, max_attempts is never reached, and the recipient gets
	// a duplicate on every boot forever. Construct, THEN normalise for the next boot.
	b.router = channel.NewRouter(channel.NewDeliveryQueue(b.store))
	b.recoverStrandedDeliveries()

	// Name the gap out loud rather than leaving the operator to infer it from a channel that
	// silently never delivers: enabled-but-unwired is a configuration that cannot work.
	b.warnTelegramTokenWithoutFlag()

	var enabledButUnwired []string
	for _, reg := range channelRegistrars {
		if !reg.enabled(b) {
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
	if cfg.Camera.Enabled {
		// camera_capture drives the physical camera. Its RiskDangerous declaration reaches the
		// authority engine, but the authority engine is a per-turn level, not a live per-call
		// gesture: without an explicit gate an already-elevated turn (or an injection-steered one)
		// takes a photo with no operator confirmation. The tool no longer papers over that by
		// hardcoding granted consent; it submits granted only when an enabled gate actually confirmed
		// THIS call, so camera.require_consent can still block an unconfirmed capture. Auto-gate it,
		// like browser_evaluate, so reaching Execute means the operator approved this specific capture
		// and that approval IS the consent.
		name := (&agenttools.CameraCaptureTool{}).Name()
		if !slices.Contains(gated, name) {
			gated = append(gated, name)
		}
		warnUngatedCamera(cfg, name)
	}
	return gated
}

// warnUngatedBrowserEvaluate tells the operator, at boot, when the auto-gate they are relying on is
// not actually in force.
//
// The architecture data described this mitigation unconditionally -- "browser_evaluate is
// default-gated as RCE-equivalent whenever the browser runtime is enabled" -- and omitted the
// approvals.enabled precondition (KOP-108 (#342)). That data is not a README: it is the substrate the agent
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
	const msg = "browser_evaluate runs arbitrary in-page JavaScript (RCE-equivalent) and is in the gated set, but approvals.enabled=false so gating does not block it: it will execute on request with a warning. Set approvals.enabled=true to make the gate effective, or disable the browser runtime."
	bootAdvisory(msg, func() {
		log.Warn().
			Str("tool", toolName).
			Bool("browser_enabled", true).
			Bool("approvals_enabled", false).
			Msg(msg)
	})
}

// warnUngatedCamera tells the operator, at boot, that the camera_capture auto-gate they may be
// relying on for per-capture consent is not actually in force when approvals are disabled.
//
// It is the camera analogue of warnUngatedBrowserEvaluate: with approvals.enabled=false the gate is
// a no-op, so camera_capture executes on request without an interactive per-capture confirmation. The
// tool then submits UNCONFIRMED consent (never a hardcoded grant), so camera.require_consent stays the
// live hard gate that blocks the capture. It ADVISES and does not restrict, matching the
// advise-not-parent posture; the operator may have disabled approvals deliberately.
func warnUngatedCamera(cfg *core.Config, toolName string) {
	if cfg.Approvals.Enabled {
		return
	}
	const msg = "camera_capture drives the physical camera and is in the gated set, but approvals.enabled=false so the approval gate does not block it: it will capture on request with a warning, recording consent as unconfirmed rather than granted. Set approvals.enabled=true to make the approval gate effective, set camera.require_consent=true to block unconfirmed captures, or disable the camera runtime."
	bootAdvisory(msg, func() {
		log.Warn().
			Str("tool", toolName).
			Bool("camera_enabled", true).
			Bool("approvals_enabled", false).
			Msg(msg)
	})
}

// warnUnattendedCameraCapture tells the operator, at boot, when the opt-ins that let a turn with no
// human present trigger a physical camera capture are in force together: camera.enabled,
// approvals.enabled=false, and camera.require_consent=false. With all three set the interactive gate
// is a no-op AND require_consent is off, so the unconfirmed-consent capture the tool submits is not
// blocked by anything.
//
// The turn class this is about is the AUTONOMOUS one (cron/agency), which resolves to
// AuthoritySelfGenerated and therefore CLEARS the RiskDangerous authority floor camera_capture sits
// behind. An ambient listen turn does NOT: PresetListen pins it to AuthorityExternal, and the policy
// engine denies a RiskDangerous tool below AuthoritySelfGenerated whatever these three settings say
// (pinned by TestAuthorityFloor_AmbientTurnCannotInvokeDangerousTool in internal/agent/policy).
// This advisory previously named the ambient case and listed listen.enabled as a trigger, which was
// wrong in both directions: it warned about a capture the floor already refused, and it stayed silent
// for the autonomous capture that can really happen when listen is off.
//
// It ADVISES and does not restrict, matching the advise-not-parent posture: every one is a
// non-default opt-in the operator may want. But a compound exposure that no single setting names is
// exactly what an operator should hear from their own daemon rather than discover in the field.
func warnUnattendedCameraCapture(cfg *core.Config) {
	unattendedCameraExposed := cfg.Camera.Enabled && !cfg.Approvals.Enabled &&
		!cfg.Camera.RequireConsent
	if !unattendedCameraExposed {
		return
	}
	const msg = "camera.enabled while approvals.enabled=false and camera.require_consent=false: an autonomous (cron/agency) turn can trigger a camera_capture with no approval prompt and no per-capture consent, so a photo can be taken with no human present. Enable approvals.enabled, or set camera.require_consent=true, to restore a gate. Ambient listen turns are separately refused by the authority floor and are not affected by this."
	bootAdvisory(msg, func() {
		log.Warn().
			Bool("camera_enabled", true).
			Bool("approvals_enabled", false).
			Bool("camera_require_consent", false).
			Msg(msg)
	})
}

// ── Phase 10: Pipeline assembly ─────────────────────────────────────────────
func (b *daemonBuilder) phasePipeline() error {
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
	// Boot coherence advisory: an always-on mic that can trigger a camera capture with no human.
	warnUnattendedCameraCapture(b.cfg)
	warnPopulatedButDisabledSections(b.cfg)
	warnUnsupportedConfigKeys(b.opts.ConfigPath)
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
		// One resolution, shared with the mechanic: see browserruntime.ResolveProfileDir for why
		// CDP needs a dedicated profile and why the managed default lives in the workspace. The
		// mechanic reclaims ORPHANED managed profiles, so a second copy of this rule here could
		// have it propose deleting the profile the agent is logged in with.
		bcfg.ProfileDir = browserruntime.ResolveProfileDir(*b.cfg, b.opts.ConfigPath)
		b.browser = browser.NewBrowser(browserruntime.ConfigFromCore(bcfg, b.cfg.SandboxApplier()))
	}

	b.eventBus = api.NewEventBus(256)
	productKnowledgeSvc, productKnowledgeErr := productknowledge.NewServiceFromCandidates(
		productknowledge.CandidateRoots(filepath.Join(core.ConfigDir(), "product-knowledge")),
	)
	if productKnowledgeErr != nil {
		bootAdvisory("product knowledge source unavailable: the agent cannot answer questions about itself from the embedded pack", func() {
			log.Warn().Err(productKnowledgeErr).Msg("product knowledge source unavailable")
		})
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

	// The loop cannot verify its own answers without this, and an absent judge degrades every turn
	// instead of degrading the check, so it is a boot precondition rather than an optional dep.
	draftJudge := newDraftAnswerJudge(b.llmSvc, b.cfg)
	if draftJudge == nil {
		return errNoDraftAnswerJudge
	}

	b.pipe = pipeline.New(pipeline.PipelineDeps{
		Store:                 b.store,
		LLM:                   b.llmSvc,
		SlowPathNotifier:      slowPathRouterNotifier{router: b.router},
		ToolWorkLedgerEntries: b.cfg.Session.ToolWorkLedgerEntries,
		Injection:             &injectionAdapter{det: b.injection},
		Retriever:             &retrieverAdapter{r: b.retriever, intent: pipeline.NewSemanticIntentClassifier(b.embedClient)},
		Skills:                &skillAdapter{matcher: b.skillMatcher, tools: b.tools, store: b.store},
		Executor: &executorAdapter{
			llmSvc:     b.llmSvc,
			draftJudge: draftJudge,
			// Read from the SAME config field newDraftAnswerJudge routes on, so the loop's belief
			// about the judge's independence cannot drift from where the judge actually runs.
			judgeIndependentlyRouted: strings.TrimSpace(b.cfg.Agent.GroundingJudgeModel) != "",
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
			browserActuation:         browserActuationLabel(b.cfg.Browser),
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
		DelegationDisabled:    !b.cfg.Agent.DelegationEnabled,
		GroundingJudgeEnabled: b.cfg.Agent.GroundingJudgeEnabled,
		GroundingJudgeModel:   b.cfg.Agent.GroundingJudgeModel,
	})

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

// warnUnsupportedConfigKeys tells the operator, at boot, when their config file contains keys the
// runtime cannot read.
//
// toml.Unmarshal silently drops any key matching no struct field, so a typo, a key removed in an
// earlier version, or one renamed under a new name looks configured and does nothing. Nothing said
// so, which is why this exists: on the operator's own prod config the detector immediately found
// planner.max_normalization_retries (zero occurrences anywhere in source) and skills.network_allowed
// (KOP-85 (#318)'s removed phantom knob, whose dashboard control still advertises outbound network access for
// plugin scripts with nothing behind it). A security-adjacent setting reading as configured while
// having no reader is the worst version of this class.
//
// Reads the file rather than inspecting the parsed Config, because by the time Config exists the
// unknown keys are already gone -- that is the defect. A read failure is SILENT here: boot has
// already loaded this file successfully, so a failure now is a race or a permissions oddity rather
// than an operator error, and an advisory about the advisory would be noise.
//
// ADVISES and does not restrict, per the same rule as its sibling: it never edits the operator's
// config. Commenting out or stripping those keys is KOP-91 (#324)'s remaining half and needs a backup, a
// BOM-free TOML-valid write and a config-load re-check before it can be safe.
func warnUnsupportedConfigKeys(configPath string) {
	if strings.TrimSpace(configPath) == "" {
		return
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return
	}
	keys, err := core.UnsupportedConfigKeys(data)
	if err != nil || len(keys) == 0 {
		return
	}
	const msg = "the configuration file sets keys this version cannot read, so they have no effect: correct a typo, or remove the key if it belonged to an earlier version"
	bootAdvisory(fmt.Sprintf("%s %v", msg, keys), func() {
		log.Warn().
			Strs("unsupported_keys", keys).
			Int("count", len(keys)).
			Str("config", configPath).
			Msg(msg)
	})
}

// warnPopulatedButDisabledSections tells the operator, at boot, when they have configured a subsystem
// and left it switched off.
//
// The failure this surfaces is silent and reads as configured, which is the worst combination: a
// [browser] section carrying backend, cdp_port, profile_dir, headless and timeout_seconds but no
// `enabled` key registered ZERO browser tools, and nothing said so. The agent reported having no
// browser, which invites diagnosing a broken tool or a bad model rather than one absent boolean
// (KOP-148 (#385)).
//
// One aggregated line rather than one per section: with 31 sections carrying an enable flag, a line
// each would be noise on a rich config, and noise is how a real warning gets scrolled past. It
// ADVISES and does not restrict - staging configuration for later is legitimate, and enabling a
// subsystem on the operator's behalf would be parenting.
func warnPopulatedButDisabledSections(cfg *core.Config) {
	if cfg == nil {
		return
	}
	inert := core.PopulatedButDisabledSections(*cfg)
	if len(inert) == 0 {
		return
	}
	keys := make([]string, 0, len(inert))
	for _, s := range inert {
		keys = append(keys, s.EnableKey)
	}
	const msg = "some subsystems are configured but switched off, so their capabilities are absent even though the settings look complete: set the named key to true to activate one, or leave it if you are staging the configuration for later"
	bootAdvisory(fmt.Sprintf("%s %v", msg, keys), func() {
		log.Warn().
			Strs("enable_keys", keys).
			Int("sections", len(inert)).
			Msg(msg)
	})
}
