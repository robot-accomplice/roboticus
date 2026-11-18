package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/api"
	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/mcp"
	"kopos/internal/pipeline"
	"kopos/internal/schedule"
)

// run starts all subsystems. Called from Start() in a goroutine after the
// daemon lifecycle context has been created.
func (d *Daemon) run(ctx context.Context) {
	if d.skillInv != nil {
		d.skillInv.StartWatchers(ctx, &d.wg)
	}

	// Config hot-reload: seed with the boot config (viper env/flag overlays
	// intact) and poll the file for changes. The poll goroutine exits with
	// the daemon lifecycle ctx.
	if d.configWatcher != nil {
		d.configWatcher.Watch(ctx, d.cfg)
		log.Info().Str("path", d.configPath).Msg("config hot-reload watcher started")
	}

	d.startMCPSubsystem(ctx)

	// Close benchmark runs orphaned by a previous daemon instance: the dashboard
	// exercise goroutine runs on a background context, so a restart/crash mid-exercise
	// leaves the baseline_run 'running'. Only the daemon writes 'api'-initiated runs
	// per state.db, so on startup every such row is from a dead daemon (a concurrent
	// CLI run is 'cli'-initiated and untouched).
	if n, err := db.CloseDaemonOrphanedBenchmarks(ctx, d.store); err != nil {
		log.Warn().Err(err).Msg("startup: failed to close benchmark runs orphaned by a previous daemon")
	} else if n > 0 {
		log.Info().Int64("closed", n).Msg("startup: closed benchmark runs orphaned by a previous daemon")
	}

	// ── Startup Phase: Sub-agent registry (Rust parity) ──────────────────
	// Load enabled sub-agents from DB and register them.
	d.loadSubAgents(ctx)
	d.startAgencyEvaluationLoop(ctx)

	// Funding-aware routing: surface credit-exhaustion transitions to the
	// operator (paused → how to restore; restored → back in rotation).
	d.wireFundingNotifications()

	// One-time, plain-language notice for operators still on the legacy external
	// embedder, inviting them to the built-in engine that ships with this release.
	d.maybePromptEmbedderUpgrade(ctx)

	// One-time heads-up for an operator whose STT backend is the macOS on-device Speech
	// helper but who has not yet granted Speech Recognition: warn that macOS will show a
	// one-time permission prompt on first use, BEFORE any transcription triggers it.
	d.maybeWarnMacOSSpeechPermission(ctx)

	// One-time nudge for existing instances with channel history that have not
	// yet claimed an operator identity (v1.3.0 operator-identity recognition).
	d.maybeNoticeOperatorIdentity(ctx)

	// API server. Fail-loud on bind failure aborts the rest of startup.
	if !d.startAPIServer(ctx) {
		return
	}

	// Delivery worker.
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		worker := channel.NewDeliveryWorker(
			d.router.DeliveryQueue(),
			d.router.Adapters(),
			5*time.Second,
		)
		worker.Run(ctx)
	}()

	// Yield-resume approval reconciler: resumes suspended turns after the operator approves.
	// Only in the async approval model; the synchronous model resumes in-process via Wait.
	if d.cfg.Approvals.Enabled && d.cfg.Approvals.Async {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runApprovalReconciler(ctx)
		}()
	}

	// Channel listener.
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runChannelListener(ctx)
	}()

	// Startup announcements: tell the operator the agent is online on the configured
	// channels. Enqueued (the delivery worker above drains it once adapters are ready).
	d.announceStartup()

	// Cron worker.
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		instanceID, _ := os.Hostname()
		worker := schedule.NewCronWorker(d.store, instanceID, 60*time.Second,
			schedule.CronExecutorFunc(d.executeCronJob), d.errBus)
		worker.SetFeatureGate(activeFeatureGate(d.cfg, d.store))
		worker.Run(ctx)
	}()

	// Note: Telegram polling is handled by runChannelListener via router.PollAll().
	// No dedicated poller needed — PollAll calls Recv on all registered adapters.

	// Signal poll loop.
	if d.cfg.Channels.Signal != nil && d.cfg.Channels.Signal.Enabled {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runSignalPoller(ctx)
		}()
	}

	// Discord gateway (its RECEIVE path — see runDiscordGateway).
	if d.cfg.Channels.Discord != nil && d.cfg.Channels.Discord.Enabled {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runDiscordGateway(ctx)
		}()
	}

	// Slack Socket Mode (its RECEIVE path — see runSlackSocket).
	if d.cfg.Channels.Slack != nil && d.cfg.Channels.Slack.Enabled {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runSlackSocket(ctx)
		}()
	}

	// Email poll loop.
	if d.cfg.Channels.Email != nil && d.cfg.Channels.Email.Enabled {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runEmailPoller(ctx)
		}()
	}

	// Start wallet balance poller.
	startWalletPoller(ctx, d.cfg, d.store, d.appState.Keystore, &d.wg)

	// Treasury refresh loop — derives treasury_state from cached wallet balances
	// on its own slower cadence, not the application-health heartbeat.
	if d.treasuryRefreshEnabled() {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runTreasuryRefresh(ctx)
		}()
	}

	// Memory curation heartbeat — runs the post-turn memory lifecycle
	// periodically. Consolidation is only the deduplication/promotion/distillation
	// subset.
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runConsolidationHeartbeat(ctx)
	}()

	// Maintenance heartbeat — runs cache and lease cleanup on a shared
	// heartbeat runtime instead of a bespoke maintenance loop.
	if d.maintenanceHeartbeatEnabled() {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runMaintenanceHeartbeat(ctx)
		}()
	}

	// Bundled embedder sidecar — no-op unless the engine is selected and the
	// llama-server binary is provisioned; manages its own WaitGroup entry.
	d.startEmbedderSidecar(ctx)

	// Runtime-health rebind watcher — for a CONFIGURED (non-bundled) embedding
	// provider that silently degrades to the n-gram floor while its process stays
	// up, rebind to the validated bundled sidecar so degraded vectors don't poison
	// recall. No-op under the bundled engine; manages its own WaitGroup entry.
	d.startEmbedderRuntimeRebindWatcher(ctx)

	// Bundled chat host sidecar — no-op unless enabled, a chat GGUF is configured,
	// and the llama-server binary is provisioned; manages its own WaitGroup entry.
	d.startChatSidecar(ctx)

	// Bundled whisper.cpp speech-to-text sidecar - no-op unless [voice]
	// whisper_sidecar_enable is on, the pinned spec is complete, and whisper-server is
	// provisioned; manages its own WaitGroup entries.
	d.startWhisperSidecar(ctx)

	// Always-on listen loop - no-op unless [listen] enabled; joins the WaitGroup.
	d.startListenSession(ctx)

	log.Info().Msg("all subsystems started")
}

// apiServerConfigFrom translates the [server] config section into the API server's own config.
//
// A named function rather than a few lines inside startAPIServer, because this translation is
// hand-written field by field and a field left out is invisible: not a compile error, not a test
// failure, just a setting that silently does nothing.
//
// server.api_key is DELIBERATELY NOT CARRIED, and this is the single place that decides it.
// Wiring it is a one-line change and it was made once (a767ec31, reverted): the key reached
// APIKeyAuth, which then stops admitting loopback and answers 401 to any request without an
// x-api-key header. No first-party client can send one. The dashboard SPA is a pure-WebSocket
// client whose window.fetch to internal URLs is deliberately blocked and which is pinned by test
// against depending on /api/ws-ticket, so it can neither carry a header nor obtain a ticket; /ws
// demands a ticket as soon as a key is set; /api/ws-ticket itself sits inside the authenticated
// group; and the CLI's daemon client has no key flag at all. Setting the key therefore locked the
// operator out of their own dashboard with no in-product recovery, on the advice of the product's
// own generated documentation.
//
// So the honest state is: the key is accepted by config, warned about at startup
// (warnAPIKeyNotEnforced), and not enforced. Making it enforceable is one complete change -- a
// loopback-reachable dashboard and ticket endpoint, ticket acquisition in the SPA, a CLI flag, and
// a test that builds a server WITH a key and asserts / and /ws still work -- tracked as its own
// issue rather than smuggled in as a line here.
func apiServerConfigFrom(cfg *core.Config) api.ServerConfig {
	srvCfg := api.DefaultServerConfig()
	if cfg.Server.Port > 0 {
		srvCfg.Port = cfg.Server.Port
	}
	if cfg.Server.Bind != "" {
		srvCfg.Bind = cfg.Server.Bind
	}
	return srvCfg
}

// warnAPIKeyNotEnforced tells the operator, at every boot, that a key they configured is not
// protecting anything.
//
// Silence here would be the worse failure: an operator who sets api_key believes the API is
// authenticated, and a security control that is believed-on and actually-off is more dangerous
// than one that is plainly absent. Advisory, never fatal -- the daemon still starts, because
// refusing to boot over a setting the operator is entitled to have is parenting, not protecting.
func warnAPIKeyNotEnforced(cfg *core.Config) {
	if cfg.Server.APIKey == "" {
		return
	}
	log.Warn().Msg("server.api_key is set but NOT ENFORCED in this release: the HTTP API still " +
		"admits loopback callers without it, and no first-party client can present one. Do not " +
		"treat the API as authenticated. Non-loopback callers remain refused outright.")
}

// startAPIServer configures and binds the HTTP API, then serves it in a
// daemon-tracked goroutine. Binding is synchronous and FAILS LOUD: a daemon
// that cannot expose its API must not keep running half-alive (channels and
// agency staying up while clients silently reach whatever process owns the port
// — a split-brain with two live agents; recorded incident 2026-06-11). Returns
// false when the bind failed (the daemon has been cancelled and run must
// abort), true once serving has been launched.
func (d *Daemon) startAPIServer(ctx context.Context) bool {
	srvCfg := apiServerConfigFrom(d.cfg)
	warnAPIKeyNotEnforced(d.cfg)

	// ── Startup Phase: Port conflict resolution (Rust parity) ────────────
	// Check if the port is already in use and attempt to resolve.
	resolvePortConflict(srvCfg.Port)

	httpSrv := api.NewServer(ctx, srvCfg, d.appState)

	ln, err := api.Listen(httpSrv)
	if err != nil {
		log.Error().Err(err).
			Str("addr", httpSrv.Addr).
			Msg("FATAL: cannot bind API address, another process owns it; stopping the daemon instead of running half-alive")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "daemon", "api_bind", core.SevCritical)
		}
		if d.cancel != nil {
			d.cancel()
		}
		return false
	}

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		if err := api.Serve(ctx, httpSrv, ln); err != nil {
			// The API server died after a successful bind. Same fail-loud
			// contract: stop the daemon rather than continue without an API.
			log.Error().Err(err).Msg("FATAL: API server terminated; stopping the daemon")
			if d.errBus != nil {
				d.errBus.ReportIfErr(err, "daemon", "api_serve", core.SevCritical)
			}
			if d.cancel != nil {
				d.cancel()
			}
		}
	}()
	return true
}

// startMCPSubsystem connects configured MCP servers, registers their discovered
// tools in the agent ToolRegistry, then embeds the full tool descriptor set for
// semantic tool search. All steps are non-fatal startup phases (Rust parity).
func (d *Daemon) startMCPSubsystem(ctx context.Context) {
	// ── Startup Phase: MCP server connections (Rust parity) ──────────────
	// Connect to all configured MCP servers with a 30-second timeout.
	// Non-fatal: individual server failures are logged, not fatal.
	if len(d.cfg.MCP.Servers) > 0 {
		mcpCtx, mcpCancel := context.WithTimeout(ctx, 30*time.Second)
		// OAuth-authorized servers apply + auto-refresh their keystore token on connect;
		// a nil keystore or unauthorized server simply connects without the Bearer.
		mcpKS, _ := core.OpenKeystoreMachineForConfig(d.cfg)
		mcpServers, authErrs := mcp.ConfigsFromCoreEntriesWithAuth(mcpCtx, d.cfg.MCP.Servers, mcpKS)
		for _, authErr := range authErrs {
			if d.errBus != nil {
				d.errBus.ReportIfErr(authErr, "mcp", "oauth_bearer_resolve", core.SevWarning)
			}
		}
		connected := d.appState.MCP.ConnectAll(mcpCtx, mcpServers)
		mcpCancel()
		log.Info().Int("connected", connected).Int("configured", len(d.cfg.MCP.Servers)).Msg("MCP server connections established")

		// Register MCP-discovered tools in the agent's ToolRegistry so they
		// appear alongside builtins during inference.
		if d.appState.Tools != nil && connected > 0 {
			mcpTools := agenttools.RegisterMCPTools(d.appState.Tools, d.appState.MCP)
			log.Info().Int("mcp_tools", mcpTools).Msg("MCP tools registered in agent tool registry")
		}

		// Register the read-only mcp_status tool regardless of how many servers connected:
		// its whole job is to surface the CONFIGURED-but-unconnected servers (needs `mcp
		// auth`) that RegisterMCPTools — which bridges connected tools only — cannot show.
		if d.appState.Tools != nil && len(d.cfg.MCP.Servers) > 0 {
			d.appState.Tools.Register(agenttools.NewMcpStatusTool(d.cfg.MCP.Servers, d.appState.MCP))
		}
	}

	// Tool embeddings for semantic tool search (Rust parity:
	// the Rust implementation). Runs AFTER all tools are
	// registered (builtins + MCP bridges) so the embedding pass
	// covers the full set. One batch call; failures are non-fatal
	// (ranker falls back to always_include-only selection).
	d.embedToolDescriptors(ctx)
}

// embedToolDescriptors embeds the tool descriptors now and again after every
// embedder provider change. Vectors from different providers have different
// dimensions and never match, so descriptors embedded before the bundled sidecar
// bound scored every tool 0 against sidecar queries (KOP-404). While the bundled
// embedder is still starting, the boot embed runs in the background so it waits
// for the bind without blocking startup.
func (d *Daemon) embedToolDescriptors(ctx context.Context) {
	if d.appState.Tools == nil || d.embedClient == nil {
		return
	}
	d.embedClient.OnProviderChange(func() { d.goEmbedToolDescriptors(ctx) })
	if d.embedClient.Starting() {
		d.goEmbedToolDescriptors(ctx)
		return
	}
	d.embedToolDescriptorsOnce(ctx)
}

func (d *Daemon) goEmbedToolDescriptors(ctx context.Context) {
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.embedToolDescriptorsOnce(ctx)
	}()
}

func (d *Daemon) embedToolDescriptorsOnce(ctx context.Context) {
	if err := d.appState.Tools.EmbedDescriptors(ctx, d.embedClient); err != nil {
		log.Warn().Err(err).Msg("tool descriptor embedding failed; tool pruning will degrade to always_include-only")
	}
}

// executeCronJob runs a single scheduled job through the cron pipeline preset
// and delivers the outcome to the job's configured channel. It is the
// schedule.CronExecutorFunc body for the cron worker started in run.
func (d *Daemon) executeCronJob(ctx context.Context, job *schedule.CronJob) error {
	creator := job.CreatorAuthority
	log.Info().Str("job", job.Name).Str("job_id", job.ID).Str("agent", job.AgentID).
		Str("creator_authority", core.AuthorityName(creator)).Msg("cron job executing")
	input := pipeline.Input{
		// Cap the run at the authority of whoever created or last changed the job, so a job a
		// Peer wrote cannot run with the SelfGenerated authority PresetCron otherwise grants.
		CronCreatorAuthority: &creator,
		// Bind any unbound location placeholder ("current location") the task
		// was authored with to the agent's configured home location, so a
		// location-relative scheduled task (e.g. daily weather) targets the real
		// place instead of a web provider's datacenter default. No-op when no
		// home location is configured.
		Content: schedule.BindLocationPlaceholders(job.PayloadJSON, d.cfg.Agent.HomeLocation),
		AgentID: job.AgentID,
		// Autonomous turn: an honest capability denial (a cron task
		// asking for more than the agent can do) must complete the job
		// with an honest result, not be retried into guard exhaustion.
		Autonomous: true,
	}
	if input.Content == "" {
		input.Content = fmt.Sprintf("Execute scheduled job: %s", job.Name)
	}
	input.Content = cronPrompt(job, input.Content)
	outcome, err := pipeline.RunPipeline(ctx, d.pipe, pipeline.PresetCron(), input)
	if err != nil {
		log.Error().Err(err).Str("job", job.Name).Msg("cron job pipeline failed")
		// A retry re-runs the whole agentic turn. If a side-effecting tool already committed in
		// this attempt, say so, so the worker ends the run instead of replaying it (KOP-100 (#334)).
		return d.markUnsafeToRetry(ctx, job.Name, err)
	}

	// Deliver the pipeline outcome to the configured channel. A quiet silent run returns
	// schedule.ErrQuietRun, which the worker records as a quiet success. The queue is read only
	// when a router exists: an empty or quiet outcome never touches it.
	var dq *channel.DeliveryQueue
	if d.router != nil {
		dq = d.router.DeliveryQueue()
	}
	if err := deliverCronOutcome(dq, job, outcome.Content); err != nil {
		if !errors.Is(err, schedule.ErrQuietRun) {
			log.Error().Err(err).Str("job", job.Name).Msg("cron job delivery failed")
		}
		return err
	}
	return nil
}

var errCronDeliveryDisabled = errors.New("cron delivery disabled")

// cronDeliveryMaxAttempts matches the delivery queue's own default for a plain Enqueue, so adding an
// idempotency key changed the dedup behaviour and nothing else.
const cronDeliveryMaxAttempts = 5

func enqueueCronOutcomeForDelivery(dq *channel.DeliveryQueue, job *schedule.CronJob, content string) error {
	if dq == nil || job == nil || strings.TrimSpace(content) == "" {
		return errCronDeliveryDisabled
	}
	mode := strings.TrimSpace(job.DeliveryMode)
	if mode == "" || mode == "none" {
		return errCronDeliveryDisabled
	}
	channelName := strings.TrimSpace(job.DeliveryChannel)
	if channelName == "" {
		return fmt.Errorf("cron job %s configured for %s delivery without delivery_channel", job.ID, mode)
	}
	recipient := strings.TrimSpace(job.DeliveryRecipient)
	if recipient == "" {
		return fmt.Errorf("cron job %s configured for %s delivery on %s without delivery_recipient", job.ID, mode, channelName)
	}
	// Idempotency key = job + OCCURRENCE. A retry of this firing re-runs the whole turn and would
	// otherwise enqueue a second copy of the same digest; tomorrow's firing carries a new occurrence
	// id and is not suppressed. The queue already supported a key on this path and simply was not
	// given one (KOP-110 (#344)).
	//
	// An empty occurrence id (a job dispatched by something that does not mint one, e.g. the
	// run-now route) falls back to no key rather than to a constant: a shared constant key would
	// dedupe EVERY manual run against the first one, which is a silent delivery outage rather than
	// a duplicate.
	key := ""
	if occurrence := strings.TrimSpace(job.RunOccurrenceID); occurrence != "" {
		key = "cron:" + job.ID + ":" + occurrence
	}
	dq.EnqueueWithOptions(channelName, recipient, content, key, cronDeliveryMaxAttempts)
	log.Info().
		Str("job", job.Name).
		Str("channel", channelName).
		Str("recipient", recipient).
		Str("mode", mode).
		Msg("cron job outcome enqueued for delivery")
	return nil
}

// runChannelListener polls all registered adapters and dispatches to the pipeline.
func (d *Daemon) runChannelListener(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Stop takes no more messages off the wire once shutdown begins: the worker drains
			// before the context is cancelled, and it drops what is submitted during the drain.
			// A message left on the wire is delivered on the next start.
			if d.stopping.Load() {
				return
			}
			messages := d.router.PollAll(ctx)
			for _, msg := range messages {
				m := msg
				d.bgWorker.Submit("inbound:"+m.Platform, func(bgCtx context.Context) {
					d.handleInbound(bgCtx, m)
				})
			}
		}
	}
}
