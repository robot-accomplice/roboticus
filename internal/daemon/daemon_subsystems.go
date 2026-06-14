package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/agencyexec"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/api"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/mcp"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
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

	// ── Startup Phase: MCP server connections (Rust parity) ──────────────
	// Connect to all configured MCP servers with a 30-second timeout.
	// Non-fatal: individual server failures are logged, not fatal.
	if len(d.cfg.MCP.Servers) > 0 {
		mcpCtx, mcpCancel := context.WithTimeout(ctx, 30*time.Second)
		mcpServers := mcp.ConfigsFromCoreEntries(d.cfg.MCP.Servers)
		connected := d.appState.MCP.ConnectAll(mcpCtx, mcpServers)
		mcpCancel()
		log.Info().Int("connected", connected).Int("configured", len(d.cfg.MCP.Servers)).Msg("MCP server connections established")

		// Register MCP-discovered tools in the agent's ToolRegistry so they
		// appear alongside builtins during inference.
		if d.appState.Tools != nil && connected > 0 {
			mcpTools := agenttools.RegisterMCPTools(d.appState.Tools, d.appState.MCP)
			log.Info().Int("mcp_tools", mcpTools).Msg("MCP tools registered in agent tool registry")
		}
	}

	// Tool embeddings for semantic tool search (Rust parity:
	// roboticus-agent/src/tool_search.rs). Runs AFTER all tools are
	// registered (builtins + MCP bridges) so the embedding pass
	// covers the full set. One batch call; failures are non-fatal
	// (ranker falls back to always_include-only selection).
	if d.appState.Tools != nil && d.embedClient != nil {
		if err := d.appState.Tools.EmbedDescriptors(ctx, d.embedClient); err != nil {
			log.Warn().Err(err).Msg("tool descriptor embedding failed; tool pruning will degrade to always_include-only")
		}
	}

	// ── Startup Phase: Sub-agent registry (Rust parity) ──────────────────
	// Load enabled sub-agents from DB and register them.
	d.loadSubAgents(ctx)
	d.startAgencyEvaluationLoop(ctx)

	// API server.
	srvCfg := api.DefaultServerConfig()
	if d.cfg.Server.Port > 0 {
		srvCfg.Port = d.cfg.Server.Port
	}
	if d.cfg.Server.Bind != "" {
		srvCfg.Bind = d.cfg.Server.Bind
	}

	// ── Startup Phase: Port conflict resolution (Rust parity) ────────────
	// Check if the port is already in use and attempt to resolve.
	resolvePortConflict(srvCfg.Port)

	httpSrv := api.NewServer(ctx, srvCfg, d.appState)

	// Bind synchronously and FAIL LOUD on error. A daemon that cannot expose
	// its API must not keep running half-alive: channels and agency would stay
	// up while clients silently reach whatever process owns the port — a
	// split-brain with two live agents (recorded incident 2026-06-11: a stale
	// dev server squatted the port; production logged one ERR and carried on
	// serving channels portlessly).
	ln, err := api.Listen(httpSrv)
	if err != nil {
		log.Error().Err(err).
			Str("addr", httpSrv.Addr).
			Msg("FATAL: cannot bind API address — another process owns it; stopping the daemon instead of running half-alive")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "daemon", "api_bind", core.SevCritical)
		}
		if d.cancel != nil {
			d.cancel()
		}
		return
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

	// Channel listener.
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runChannelListener(ctx)
	}()

	// Cron worker.
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		instanceID, _ := os.Hostname()
		worker := schedule.NewCronWorker(d.store, instanceID, 60*time.Second,
			schedule.CronExecutorFunc(func(ctx context.Context, job *schedule.CronJob) error {
				log.Info().Str("job", job.Name).Str("agent", job.AgentID).Msg("cron job executing")
				input := pipeline.Input{
					Content: job.PayloadJSON,
					AgentID: job.AgentID,
					// Autonomous turn: an honest capability denial (a cron task
					// asking for more than the agent can do) must complete the job
					// with an honest result, not be retried into guard exhaustion.
					Autonomous: true,
				}
				if input.Content == "" {
					input.Content = fmt.Sprintf("Execute scheduled job: %s", job.Name)
				}
				outcome, err := pipeline.RunPipeline(ctx, d.pipe, pipeline.PresetCron(), input)
				if err != nil {
					log.Error().Err(err).Str("job", job.Name).Msg("cron job pipeline failed")
					return err
				}

				// Deliver the pipeline outcome to the configured channel.
				if outcome.Content != "" {
					if err := enqueueCronOutcomeForDelivery(d.router.DeliveryQueue(), job, outcome.Content); err != nil {
						if !errors.Is(err, errCronDeliveryDisabled) {
							log.Error().Err(err).Str("job", job.Name).Msg("cron job delivery failed")
							return err
						}
					}
				}

				return nil
			}), d.errBus)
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

	log.Info().Msg("all subsystems started")
}

var errCronDeliveryDisabled = errors.New("cron delivery disabled")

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
	dq.Enqueue(channelName, recipient, content)
	log.Info().
		Str("job", job.Name).
		Str("channel", channelName).
		Str("recipient", recipient).
		Str("mode", mode).
		Msg("cron job outcome enqueued for delivery")
	return nil
}

func (d *Daemon) consolidationHeartbeatInterval() time.Duration {
	if secs := d.cfg.Heartbeat.MemoryIntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if secs := d.cfg.Heartbeat.IntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return time.Hour
}

func (d *Daemon) treasuryRefreshEnabled() bool {
	return d.cfg.Heartbeat.TreasuryIntervalSeconds > 0
}

func (d *Daemon) treasuryRefreshInterval() time.Duration {
	if secs := d.cfg.Heartbeat.TreasuryIntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func (d *Daemon) newTreasuryRefresh() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.TreasuryLoopTask{Store: d.store}
	interval := d.treasuryRefreshInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Financial = interval
	return daemon, intervals, func() *schedule.TickContext {
		return &schedule.TickContext{
			SurvivalTier: core.SurvivalTierStable,
			Timestamp:    time.Now(),
		}
	}
}

func (d *Daemon) newConsolidationHeartbeat() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.MemoryLoopTask{
		Consolidate: func(ctx context.Context, force bool) string {
			report := pipeline.RunMemoryConsolidation(ctx, d.store, force, pipeline.ConsolidationOpts{
				EmbedClient: d.embedClient,
				LLMService:  d.llm,
			})
			event := log.Info()
			if report.Indexed == 0 && report.Deduped == 0 && report.Promoted == 0 && report.Pruned == 0 {
				event = log.Debug()
			}
			event.
				Int("indexed", report.Indexed).
				Int("deduped", report.Deduped).
				Int("promoted", report.Promoted).
				Int("pruned", report.Pruned).
				Msg("memory curation completed")
			return fmt.Sprintf("indexed=%d deduped=%d promoted=%d pruned=%d", report.Indexed, report.Deduped, report.Promoted, report.Pruned)
		},
	}
	interval := d.consolidationHeartbeatInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Memory = interval
	return daemon, intervals, func() *schedule.TickContext {
		return &schedule.TickContext{
			SurvivalTier: core.SurvivalTierStable,
			Timestamp:    time.Now(),
		}
	}
}

func (d *Daemon) maintenanceHeartbeatEnabled() bool {
	return d.cfg.Heartbeat.MaintenanceIntervalSeconds > 0 || d.cfg.Heartbeat.IntervalSeconds > 0
}

func (d *Daemon) maintenanceHeartbeatInterval() time.Duration {
	if secs := d.cfg.Heartbeat.MaintenanceIntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if secs := d.cfg.Heartbeat.IntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func (d *Daemon) newMaintenanceHeartbeat() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.MaintenanceLoopTask{
		Store:             d.store,
		Database:          d.store,
		BackupsEnabled:    d.cfg.Backups.Enabled,
		BackupDir:         d.cfg.Backups.Directory,
		BackupRetention:   d.cfg.Backups.RetentionDays,
		BackupMaxCount:    d.cfg.Backups.MaxCount,
		BackupInterval:    time.Duration(d.cfg.Backups.DatabaseSnapshotIntervalMinutes) * time.Minute,
		IntegrityInterval: time.Duration(d.cfg.Backups.IntegrityCheckIntervalMinutes) * time.Minute,
		RepairDerived: func(ctx context.Context, repair bool) (string, string, error) {
			report, err := d.store.RepairDerivedStructures(ctx, repair)
			return report.Status, report.Detail, err
		},
		// Periodic self-heal: the same RunHygiene pipeline behind
		// `mechanic --repair`, so repair classes reach every install without
		// operator action (daily cadence).
		Hygiene: func(ctx context.Context) (string, error) {
			report, err := d.store.RunHygiene(ctx, d.cfg.Mechanic.QuarantineRetentionDays, time.Now().UTC())
			if err != nil {
				return "", err
			}
			return fmt.Sprintf(
				"staled=%d quarantined=%d accretion_pruned=%d churn_questions_removed=%d decisions_pruned=%d",
				report.StaledMemories+report.VolatileToolEventStaled,
				report.QuarantinedRows+report.VolatileToolEventQuarantined,
				report.AgencyAccretionPruned, report.AgencyChurnQuestionsRemoved, report.AgencyDecisionsPruned), nil
		},
		HygieneInterval: 24 * time.Hour,
	}
	interval := d.maintenanceHeartbeatInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Memory = interval
	return daemon, intervals, func() *schedule.TickContext {
		return &schedule.TickContext{
			SurvivalTier: core.SurvivalTierStable,
			Timestamp:    time.Now(),
		}
	}
}

// runConsolidationHeartbeat runs memory curation on a periodic schedule.
// Matches Rust's heartbeat-triggered MemoryPrune signal.
func (d *Daemon) runConsolidationHeartbeat(ctx context.Context) {
	// Initial delay to let the system settle after startup.
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}

	daemon, intervals, tickCtxFn := d.newConsolidationHeartbeat()
	log.Info().Dur("interval", intervals.Memory).Msg("memory curation heartbeat started")
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
}

func (d *Daemon) runTreasuryRefresh(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}

	daemon, intervals, tickCtxFn := d.newTreasuryRefresh()
	log.Info().Dur("interval", intervals.Financial).Msg("treasury refresh loop started")
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
}

func (d *Daemon) runMaintenanceHeartbeat(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}

	daemon, intervals, tickCtxFn := d.newMaintenanceHeartbeat()
	log.Info().Dur("interval", intervals.Memory).Msg("maintenance heartbeat started")
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
}

// discoverTelegramChatIDs extracts known Telegram chat IDs from existing
// sessions in the database. This bootstraps the allowlist from prior
// interactions so DenyOnEmpty works correctly without manual config.
func discoverTelegramChatIDs(store *db.Store) []int64 {
	rows, err := store.QueryContext(context.Background(),
		`SELECT DISTINCT scope_key FROM sessions WHERE scope_key LIKE '%telegram%'`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[int64]bool)
	for rows.Next() {
		var scope string
		if rows.Scan(&scope) != nil {
			continue
		}
		// scope format: "peer:telegram:CHATID"
		parts := strings.SplitN(scope, ":", 3)
		if len(parts) >= 3 {
			if chatID, err := strconv.ParseInt(parts[2], 10, 64); err == nil {
				seen[chatID] = true
			}
		}
	}

	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		log.Info().Ints64("chat_ids", ids).Msg("telegram: discovered allowed chat IDs from sessions")
	}
	return ids
}

// resolveChannelToken resolves a channel token from env var or keystore.
func resolveChannelToken(envName, keystoreName string, ks *core.Keystore) string {
	if envName != "" {
		if val := os.Getenv(envName); val != "" {
			return val
		}
	}
	if ks != nil && ks.IsUnlocked() {
		if val := ks.GetOrEmpty(keystoreName); val != "" {
			return val
		}
	}
	return ""
}

// runSignalPoller polls the Signal adapter for inbound messages in a loop.
func (d *Daemon) runSignalPoller(ctx context.Context) {
	log.Info().Msg("signal poller started")
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	signalAdapter := d.router.GetAdapter("signal")
	if signalAdapter == nil {
		log.Warn().Msg("signal adapter not registered, poller exiting")
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			msg, err := signalAdapter.Recv(ctx)
			if err != nil {
				log.Warn().Err(err).Msg("signal recv error")
				continue
			}
			if msg == nil {
				continue
			}
			m := *msg
			d.bgWorker.Submit("inbound:signal", func(bgCtx context.Context) {
				d.handleInbound(bgCtx, m)
			})
		}
	}
}

// runEmailPoller drains the email adapter buffer while the runtime-owned mail
// service performs IMAP/POP3 polling behind the adapter compatibility seam.
func (d *Daemon) runEmailPoller(ctx context.Context) {
	log.Info().Msg("email poller started")
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	emailAdapter := d.router.GetAdapter("email")
	if emailAdapter == nil {
		log.Warn().Msg("email adapter not registered, poller exiting")
		return
	}
	if poller, ok := emailAdapter.(interface{ StartMailPoller(context.Context) error }); ok {
		d.bgWorker.Submit("email:mail-poller", func(bgCtx context.Context) {
			if err := poller.StartMailPoller(bgCtx); err != nil && bgCtx.Err() == nil {
				log.Warn().Err(err).Msg("mail poller exited")
			}
		})
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			msg, err := emailAdapter.Recv(ctx)
			if err != nil {
				log.Warn().Err(err).Msg("email recv error")
				continue
			}
			if msg == nil {
				continue
			}
			m := *msg
			d.bgWorker.Submit("inbound:email", func(bgCtx context.Context) {
				d.handleInbound(bgCtx, m)
			})
		}
	}
}

func (d *Daemon) startAgencyEvaluationLoop(ctx context.Context) {
	d.agencyLoopMu.Lock()
	defer d.agencyLoopMu.Unlock()
	d.startAgencyEvaluationLoopLocked(ctx)
}

func (d *Daemon) startAgencyEvaluationLoopLocked(ctx context.Context) {
	// Refuse to register a new worker once shutdown has begun: Stop() has (or is
	// about to) call wg.Wait(), and a wg.Add after Wait panics. Checked under
	// agencyLoopMu (held by callers); Stop sets stopping then takes an
	// agencyLoopMu barrier before Wait, so this load can't miss the store.
	if d.stopping.Load() {
		return
	}
	if !d.agencyEvaluationEnabled() {
		return
	}
	if d.agencyLoopCancel != nil {
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	d.agencyLoopID++
	loopID := d.agencyLoopID
	d.agencyLoopCancel = cancel
	interval := d.agencyCadenceInterval()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() {
			d.agencyLoopMu.Lock()
			if d.agencyLoopID == loopID {
				d.agencyLoopCancel = nil
			}
			d.agencyLoopMu.Unlock()
		}()
		d.runAgencyEvaluation(loopCtx)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				d.runAgencyEvaluation(loopCtx)
			case <-loopCtx.Done():
				return
			}
		}
	}()
}

func (d *Daemon) applyAgencyRuntimeConfig(ctx context.Context, cfg core.AgencyConfig) (map[string]any, error) {
	if d == nil || d.cfg == nil || d.store == nil {
		return nil, errors.New("daemon agency runtime is unavailable")
	}
	d.agencyLoopMu.Lock()
	defer d.agencyLoopMu.Unlock()

	d.cfg.Agency = cfg
	d.agencySvc = newAgencyService(cfg, d.store)
	if d.agencyLoopCancel != nil {
		d.agencyLoopCancel()
		d.agencyLoopCancel = nil
		d.agencyLoopID++
	}

	loopActive := false
	if d.agencyEvaluationEnabled() {
		loopCtx := d.runtimeCtx
		if loopCtx == nil {
			loopCtx = ctx
		}
		if loopCtx == nil {
			loopCtx = context.Background()
		}
		d.startAgencyEvaluationLoopLocked(loopCtx)
		loopActive = d.agencyLoopCancel != nil
	}
	if d.eventBus != nil {
		d.eventBus.NotifyTopicChanged(api.TopicAgency)
	}
	log.Info().
		Bool("enabled", cfg.Enabled).
		Str("agency_level", cfg.AgencyLevel).
		Str("autonomy_level", cfg.AutonomyLevel).
		Int("cadence_minutes", cfg.CadenceMinutes).
		Bool("loop_active", loopActive).
		Msg("agency runtime config applied")
	return map[string]any{
		"status":           "applied",
		"restart_required": false,
		"loop_active":      loopActive,
		"cadence_minutes":  cfg.CadenceMinutes,
	}, nil
}

func (d *Daemon) agencyEvaluationEnabled() bool {
	return d != nil && d.cfg != nil && d.cfg.Agency.Enabled && d.agencySvc != nil
}

func (d *Daemon) agencyCadenceInterval() time.Duration {
	if d == nil || d.cfg == nil || d.cfg.Agency.CadenceMinutes <= 0 {
		return time.Hour
	}
	return time.Duration(d.cfg.Agency.CadenceMinutes) * time.Minute
}

func (d *Daemon) agencyExecutionLimit() int {
	if d == nil || d.cfg == nil || d.cfg.Agency.MaxConcurrentTasks < 1 {
		return 1
	}
	return d.cfg.Agency.MaxConcurrentTasks
}

func (d *Daemon) runAgencyEvaluation(ctx context.Context) {
	d.agencyLoopMu.Lock()
	svc := d.agencySvc
	d.agencyLoopMu.Unlock()
	if svc == nil {
		log.Warn().Msg("agency evaluation skipped: agency service unavailable")
		return
	}
	results, err := svc.Evaluate(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("agency evaluation failed")
		return
	}
	counts := map[string]int{}
	executionLimit := d.agencyExecutionLimit()
	executionAttempts := 0
	deferredCapacity := 0
	for _, result := range results {
		counts[result.Decision.Disposition]++
		if result.Outcome == agency.OutcomeParked {
			// One operator notification per parking event; the service skips
			// parked candidates silently until the retry horizon passes.
			d.publishAgencyOutcome(result, agency.OutcomeParked, result.Decision.Reason)
			continue
		}
		if result.Decision.Disposition == agency.DispositionExecuteAllowed {
			if executionAttempts >= executionLimit {
				deferredCapacity++
				d.updateAgencyDecisionOutcome(ctx, result.AuditID, "execution_deferred_capacity")
				continue
			}
			executionAttempts++
			d.executeAgencyDecision(ctx, result)
		}
	}
	log.Info().
		Int("candidates", len(results)).
		Int("execute_allowed", counts["execute_allowed"]).
		Int("execution_attempted", executionAttempts).
		Int("execution_deferred_capacity", deferredCapacity).
		Int("execution_limit", executionLimit).
		Int("requires_confirmation", counts["requires_confirmation"]).
		Int("propose_only", counts["propose_only"]).
		Int("blocked", counts["blocked"]).
		Msg("agency evaluation completed")
	if d.eventBus != nil {
		d.eventBus.NotifyTopicChanged(api.TopicAgency)
	}
}

func (d *Daemon) executeAgencyDecision(ctx context.Context, result agency.EvaluationResult) {
	runner := d.agencyExecutionRunner()
	if runner == nil {
		log.Warn().
			Str("candidate_id", result.Decision.CandidateID).
			Msg("agency execution skipped: pipeline runner unavailable")
		outcome := "execution_skipped_no_runner"
		d.updateAgencyDecisionOutcome(ctx, result.AuditID, outcome)
		d.publishAgencyOutcome(result, outcome, "pipeline runner unavailable")
		return
	}

	executor := agencyexec.PipelineExecutor{
		Runner:          runner,
		AgentID:         "agency",
		AgentName:       d.agencyAgentName(),
		AgencyConfig:    d.cfg.Agency,
		CloudModelRoute: d.agencyPrimaryRouteUsesCloud(),
	}
	_, err := executor.Execute(ctx, agencyCandidateFromDecision(result.Decision), result.Decision)
	if err != nil {
		log.Warn().
			Err(err).
			Str("candidate_id", result.Decision.CandidateID).
			Str("scope", result.Decision.Scope).
			Str("action_class", result.Decision.ActionClass).
			Msg("agency execution failed")
		outcome := "execution_failed"
		d.updateAgencyDecisionOutcome(ctx, result.AuditID, outcome)
		d.publishAgencyOutcome(result, outcome, err.Error())
		return
	}
	outcome := "executed"
	d.updateAgencyDecisionOutcome(ctx, result.AuditID, outcome)
	d.publishAgencyOutcome(result, outcome, "")
}

func (d *Daemon) publishAgencyOutcome(result agency.EvaluationResult, outcome, detail string) {
	if d == nil || d.cfg == nil || d.eventBus == nil || d.cfg.Agency.NotificationPolicy == core.AgencyNotificationSilentAudit {
		return
	}
	payload := map[string]any{
		"audit_id":      result.AuditID,
		"candidate_id":  result.Decision.CandidateID,
		"summary":       result.Decision.Summary,
		"scope":         result.Decision.Scope,
		"action_class":  result.Decision.ActionClass,
		"disposition":   result.Decision.Disposition,
		"outcome":       outcome,
		"detail":        detail,
		"policy":        d.cfg.Agency.NotificationPolicy,
		"origin":        "runtime",
		"operator_text": agencyOutcomeOperatorText(result.Decision, outcome, detail),
	}
	d.eventBus.PublishEvent("agency.outcome", payload)
	d.eventBus.NotifyTopicChanged(api.TopicAgency)
}

func agencyOutcomeOperatorText(decision agency.Decision, outcome, detail string) string {
	summary := strings.TrimSpace(decision.Summary)
	if summary == "" {
		summary = strings.TrimSpace(decision.CandidateID)
	}
	switch outcome {
	case "executed":
		return fmt.Sprintf("Agency action completed: %s", summary)
	case agency.OutcomeParked:
		if strings.TrimSpace(detail) != "" {
			return fmt.Sprintf("Agency parked an item that isn't making progress: %s — %s", summary, strings.TrimSpace(detail))
		}
		return fmt.Sprintf("Agency parked an item that isn't making progress: %s", summary)
	case "execution_failed":
		if strings.TrimSpace(detail) == "" {
			return fmt.Sprintf("Agency action failed: %s", summary)
		}
		return fmt.Sprintf("Agency action failed: %s (%s)", summary, strings.TrimSpace(detail))
	case "execution_skipped_no_runner":
		return fmt.Sprintf("Agency action was not executed because the runtime pipeline runner is unavailable: %s", summary)
	default:
		if strings.TrimSpace(detail) == "" {
			return fmt.Sprintf("Agency action outcome %s: %s", outcome, summary)
		}
		return fmt.Sprintf("Agency action outcome %s: %s (%s)", outcome, summary, strings.TrimSpace(detail))
	}
}

func (d *Daemon) agencyExecutionRunner() pipeline.Runner {
	if d == nil {
		return nil
	}
	if d.agencyRunner != nil {
		return d.agencyRunner
	}
	if d.pipe != nil {
		return d.pipe
	}
	return nil
}

func (d *Daemon) agencyAgentName() string {
	if d == nil || d.cfg == nil || strings.TrimSpace(d.cfg.Agent.Name) == "" {
		return "Roboticus"
	}
	return strings.TrimSpace(d.cfg.Agent.Name)
}

func (d *Daemon) agencyPrimaryRouteUsesCloud() bool {
	if d == nil || d.cfg == nil {
		return false
	}
	providerName, _, ok := strings.Cut(strings.TrimSpace(d.cfg.Models.Primary), "/")
	if !ok {
		return false
	}
	provider, ok := d.cfg.Providers[providerName]
	return ok && !provider.IsLocal
}

func (d *Daemon) updateAgencyDecisionOutcome(ctx context.Context, auditID, outcome string) {
	if d == nil || d.store == nil || strings.TrimSpace(auditID) == "" {
		return
	}
	if err := db.NewAgencyRepository(d.store).UpdateDecisionOutcome(ctx, auditID, outcome); err != nil {
		log.Warn().Err(err).Str("agency_audit_id", auditID).Str("outcome", outcome).Msg("agency decision outcome update failed")
	}
}

func agencyCandidateFromDecision(decision agency.Decision) agency.CandidateAction {
	return agency.CandidateAction{
		ID:           decision.CandidateID,
		Summary:      decision.Summary,
		Scope:        decision.Scope,
		ActionClass:  decision.ActionClass,
		EvidenceRefs: append([]string(nil), decision.EvidenceRefs...),
	}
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
