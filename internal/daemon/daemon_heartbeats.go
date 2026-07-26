package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/mechanic"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
)

// heartbeatStartupDelay lets the system settle after startup before the first
// distributed heartbeat tick fires.
const heartbeatStartupDelay = 30 * time.Second

// stableTickContext builds the per-tick context shared by every heartbeat loop:
// a stable survival tier stamped at the current time.
func stableTickContext() *schedule.TickContext {
	return &schedule.TickContext{
		SurvivalTier: core.SurvivalTierStable,
		Timestamp:    time.Now(),
	}
}

// runHeartbeatLoop applies the common startup-delay → build → log → run shape
// shared by every heartbeat. The build closure supplies the heartbeat's
// distinct daemon, intervals, and tick-context factory; logFn emits the
// heartbeat's distinct start log from the resolved intervals.
func (d *Daemon) runHeartbeatLoop(
	ctx context.Context,
	build func() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext),
	logFn func(intervals schedule.DomainIntervals),
) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(heartbeatStartupDelay):
	}

	daemon, intervals, tickCtxFn := build()
	logFn(intervals)
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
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
	return daemon, intervals, stableTickContext
}

func (d *Daemon) newConsolidationHeartbeat() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.MemoryLoopTask{
		Consolidate: func(ctx context.Context, force bool) string {
			// Defer LLM memory curation while a user turn is in flight: on a single-slot
			// local host it serializes behind the live turn on the one inference slot
			// (recorded: distillation ran mid-turn, ~60s each). force bypasses the
			// interval gate, NOT this quiescence safety — a live turn's latency wins.
			if d.inFlightTurns.Load() > 0 {
				log.Debug().Msg("memory curation: deferred (user turn in flight)")
				return "deferred: user turn in flight"
			}
			report := pipeline.RunMemoryConsolidation(ctx, d.store, force, pipeline.ConsolidationOpts{
				EmbedClient:            d.embedClient,
				LLMService:             d.llm,
				EmbeddingBackfillBatch: d.cfg.Memory.EmbeddingBackfillBatch,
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
	return daemon, intervals, stableTickContext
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
			report, err := d.store.RunHygiene(ctx, db.RetentionPolicy{
				QuarantineDays:        d.cfg.Mechanic.QuarantineRetentionDays,
				SessionDays:           d.cfg.Sessions.RetentionDays,
				FinancialDays:         d.cfg.Retention.FinancialDays,
				AuditDays:             d.cfg.Retention.AuditDays,
				SecurityDays:          d.cfg.Retention.SecurityDays,
				ScratchpadArchiveDays: d.cfg.Retention.ScratchpadArchiveDays,
			}, time.Now().UTC())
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
		// Report-only: surface that the persisted config has invalid values the
		// mechanic could heal, WITHOUT auto-rewriting (prompt-first). The operator
		// runs `roboticus mechanic repair` to apply the proposal.
		ConfigRepairsReport: d.reportConfigRepairsAvailable,
		// Report-only: surface that the agent workspace holds unambiguous
		// detritus the mechanic could quarantine, WITHOUT moving anything
		// (prompt-first). The operator runs `roboticus mechanic repair`.
		WorkspaceDetritusReport: d.reportWorkspaceDetritusAvailable,
		// Report-only: surface dead plugins / stale skills the mechanic could
		// reconcile, WITHOUT acting (prompt-first). The operator runs
		// `roboticus mechanic repair`.
		PluginsSkillsReport: d.reportPluginsSkillsAvailable,
		// Report-only: surface security posture findings, WITHOUT changing any
		// security config (the security domain never mutates). The operator runs
		// `roboticus mechanic check`.
		SecurityFindingsReport: d.reportSecurityFindingsAvailable,
		// Report-only: surface a self-heal the mechanic CONCLUDED from recorded
		// diagnostics (e.g. a memory-pressure ctx_size reduction), WITHOUT applying it
		// (the autonomic domain rewrites config; prompt-first). The operator applies via
		// `roboticus mechanic --repair`.
		AutonomicReport: d.reportAutonomicAvailable,
		// Report-only: surface how much disk the mechanic could reclaim from stale
		// safety/undo artifacts, WITHOUT deleting anything (the disk domain deletes
		// files; prompt-first). The operator applies via `roboticus mechanic --repair`.
		DiskReclaimReport: d.reportDiskReclaimAvailable,
		// Report-only: surface stuck scratchpad lifecycle state (orphaned, stranded,
		// undistilled backlog, reclaimable husks, unqueryable tags), WITHOUT moving or
		// deleting rows (prompt-first). The operator applies via
		// `roboticus mechanic repair`.
		ScratchpadReport: d.reportScratchpadAvailable,
		// Rule 14: alarm when a maintenance tick outlasts its own interval — a pass that
		// overruns is contending with live turns on a small box, a real degradation.
		OverrunBudget: d.maintenanceHeartbeatInterval(),
	}
	interval := d.maintenanceHeartbeatInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Memory = interval
	return daemon, intervals, stableTickContext
}

// runConsolidationHeartbeat runs memory curation on a periodic schedule.
// Matches Rust's heartbeat-triggered MemoryPrune signal.
func (d *Daemon) runConsolidationHeartbeat(ctx context.Context) {
	d.runHeartbeatLoop(ctx, d.newConsolidationHeartbeat, func(intervals schedule.DomainIntervals) {
		log.Info().Dur("interval", intervals.Memory).Msg("memory curation heartbeat started")
	})
}

func (d *Daemon) runTreasuryRefresh(ctx context.Context) {
	d.runHeartbeatLoop(ctx, d.newTreasuryRefresh, func(intervals schedule.DomainIntervals) {
		log.Info().Dur("interval", intervals.Financial).Msg("treasury refresh loop started")
	})
}

// reportConfigRepairsAvailable runs the single-source config-repair detector
// against the daemon's effective config path and returns a short summary when
// the persisted TOML carries invalid values the mechanic could heal. It is
// REPORT-ONLY: prompt-first (operator decision 2026-06-18) forbids the heartbeat
// from rewriting the operator's config, so this never writes — it logs a nudge
// and returns a count/field summary for the maintenance task message. An empty
// config path (embedded/test boot) or a clean config returns "".
func (d *Daemon) reportConfigRepairsAvailable(ctx context.Context) string {
	if strings.TrimSpace(d.configPath) == "" {
		return ""
	}
	// Route through the mechanic shell in PROPOSE mode (Apply=false): the
	// propose-tier config domain detects without writing, so the heartbeat
	// surfaces the proposal but never auto-rewrites the operator's config
	// (prompt-first preserved). The risk-tiered choke point in RunMechanic is
	// what guarantees this domain is not applied here.
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{ConfigPath: d.configPath}, mechanic.Options{
		Domains: []string{mechanic.DomainConfig},
		Apply:   false,
	})
	if err != nil {
		log.Warn().Err(err).Str("path", d.configPath).Msg("config_repair: heartbeat detection failed")
		return ""
	}
	if errs := rep.Errors(); len(errs) > 0 {
		log.Warn().Err(errs[0]).Str("path", d.configPath).Msg("config_repair: heartbeat detection failed")
		return ""
	}
	var repairs []core.ConfigRepair
	for _, dom := range rep.Domains {
		if dom.Domain == mechanic.DomainConfig {
			if res, ok := dom.Detail.(mechanic.ConfigProposeResult); ok {
				repairs = res.Repairs
			}
		}
	}
	if len(repairs) == 0 {
		return ""
	}
	fields := make([]string, 0, len(repairs))
	for _, r := range repairs {
		fields = append(fields, r.Field)
	}
	log.Warn().
		Int("count", len(repairs)).
		Strs("fields", fields).
		Str("path", d.configPath).
		Msg("config_repair: invalid persisted config values found; run `roboticus mechanic repair` to heal (prompt-first; heartbeat does not auto-rewrite)")
	return fmt.Sprintf("%d (%s)", len(repairs), strings.Join(fields, ","))
}

// reportAutonomicAvailable runs the autonomic domain in PROPOSE mode against recorded
// turn_diagnostics and returns a short summary when the mechanic CONCLUDES a self-heal
// (e.g. a memory-pressure ctx_size reduction). REPORT-ONLY: the autonomic domain rewrites
// config, so the heartbeat surfaces the recommendation but never applies it (prompt-first);
// the operator applies via `roboticus mechanic repair`. An empty config path / store /
// config, or a healthy host, returns "".
func (d *Daemon) reportAutonomicAvailable(ctx context.Context) string {
	if strings.TrimSpace(d.configPath) == "" || d.store == nil || d.cfg == nil {
		return ""
	}
	// RegisteredToolNames lets the wiring domain check the operator's approval gates against the
	// REAL tool surface. Supplied only here: the daemon is the one caller holding the COMPLETE
	// registry (built-ins plus synced plugin tools), and a partial list would report correctly
	// gated tools as inert -- a false alarm on a security knob.
	deps := mechanic.Deps{Store: d.store, Config: d.cfg, ConfigPath: d.configPath}
	if d.tools != nil {
		deps.RegisteredToolNames = d.tools.Names()
	}
	// The keystore holds the OAuth grants the capability domain reads. Supplied only when it is
	// actually unlocked: the domain declines its grant checks without one rather than reporting
	// every grant as missing.
	if d.ks != nil && d.ks.IsUnlocked() {
		deps.CapabilitySecrets = d.ks
	}
	// The registered guard set, for the loops domain's never-fired inventory. Taken from the same
	// default registry the pipeline builds its chains from, so the two cannot name different guards.
	deps.ActiveGuardNames = pipeline.NewDefaultGuardRegistry().GuardNames()
	rep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		// From the coverage registry, not a literal slice: heartbeatDomains is what the gate
		// checks against ReportableDomains, so the list the runtime uses and the list the gate
		// verifies are the same object rather than two that agree until one is edited.
		Domains: domainsFor(hookAutonomicReport),
		Apply:   false,
	})
	if err != nil {
		log.Warn().Err(err).Msg("autonomic: heartbeat detection failed")
		return ""
	}
	if errs := rep.Errors(); len(errs) > 0 {
		log.Warn().Err(errs[0]).Msg("autonomic: heartbeat detection failed")
		return ""
	}
	var parts []string
	for _, dom := range rep.Domains {
		switch rec := dom.Detail.(type) {
		case mechanic.CtxReductionRecommendation:
			log.Warn().
				Str("reason", rec.ReasonCode).
				Int("current_ctx", rec.CurrentCtxSize).
				Int("proposed_ctx", rec.ProposedCtxSize).
				Str("evidence", rec.Evidence).
				Msg("autonomic: memory-pressure self-heal recommended; run `roboticus mechanic repair` to apply (prompt-first; heartbeat does not auto-apply)")
			parts = append(parts, fmt.Sprintf("ctx_size %d->%d", rec.CurrentCtxSize, rec.ProposedCtxSize))
		case mechanic.ToolSearchReductionRecommendation:
			log.Warn().
				Str("reason", rec.ReasonCode).
				Int("current_top_k", rec.CurrentTopK).
				Int("proposed_top_k", rec.ProposedTopK).
				Str("evidence", rec.Evidence).
				Msg("autonomic: tool-surface bloat self-heal recommended; run `roboticus mechanic repair` to apply (prompt-first; heartbeat does not auto-apply)")
			parts = append(parts, fmt.Sprintf("top_k %d->%d", rec.CurrentTopK, rec.ProposedTopK))
		case mechanic.CapabilityAnalysis:
			// A configured external capability that cannot work: an expired grant, an MCP server
			// whose tools are never called, a live admission on a channel that is gone, an API off
			// loopback. Each is invisible until it costs something.
			n := len(rec.ExpiredGrants) + len(rec.MissingGrants) + len(rec.InertMCP) + len(rec.OrphanedAdmits)
			if rec.ExposedBind != "" {
				n++
			}
			if n == 0 {
				continue
			}
			log.Warn().
				Strs("expired_oauth_grants", rec.ExpiredGrants).
				Strs("missing_oauth_grants", rec.MissingGrants).
				Strs("inert_mcp_servers", rec.InertMCP).
				Strs("orphaned_admissions", rec.OrphanedAdmits).
				Str("exposed_bind", rec.ExposedBind).
				Msg("capability: configured capabilities that cannot currently work; run `roboticus mechanic check` for the detail")
			parts = append(parts, fmt.Sprintf("capability_findings=%d", n))
		case mechanic.WiringAnalysis:
			// The wiring domain was already in the heartbeat's domain list, and its findings were
			// dropped on the floor: the switch had no case for them, so an inert feature or a
			// tool gate protecting nothing was detected every tick and reported to nobody. A
			// detector whose output is discarded is the same defect it exists to find.
			if len(rec.InertFeatures) == 0 && len(rec.InertToolGates) == 0 {
				continue
			}
			log.Warn().
				Strs("inert_features", rec.InertFeatures).
				Strs("inert_tool_gates", rec.InertToolGates).
				Int("instance_turns", rec.InstanceTurns).
				Msg("wiring: configured-but-inert findings; run `roboticus mechanic check` for the detail (prompt-first; the mechanic does not edit security posture on the operator's behalf)")
			if n := len(rec.InertFeatures); n > 0 {
				parts = append(parts, fmt.Sprintf("inert_features=%d", n))
			}
			if n := len(rec.InertToolGates); n > 0 {
				parts = append(parts, fmt.Sprintf("inert_tool_gates=%d", n))
			}
		case mechanic.ModelFitRecommendation:
			log.Warn().
				Str("reason", rec.ReasonCode).
				Str("recommended_model", rec.RecommendedID).
				Str("evidence", rec.Evidence).
				Msg("autonomic: local model is oversized for the host's measured RAM; switch via the Models page (advisory: a model switch downloads + restarts)")
			parts = append(parts, "model->"+rec.RecommendedID)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ",")
}

// reportDiskReclaimAvailable runs the propose-only disk domain and returns a short
// summary of how much disk is reclaimable from stale safety/undo artifacts.
// REPORT-ONLY: the disk domain DELETES files, so prompt-first forbids the heartbeat
// from acting (Apply=false is the choke point). It logs a nudge and returns a
// human size for the maintenance task message. An absent config or a healthy
// (nothing over-retention) tree returns "".
func (d *Daemon) reportDiskReclaimAvailable(ctx context.Context) string {
	if d.cfg == nil {
		return ""
	}
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{Config: d.cfg, ConfigPath: d.configPath}, mechanic.Options{
		Domains: []string{mechanic.DomainDisk},
		Apply:   false,
	})
	if err != nil {
		log.Warn().Err(err).Msg("disk_reclaim: heartbeat detection failed")
		return ""
	}
	if errs := rep.Errors(); len(errs) > 0 {
		log.Warn().Err(errs[0]).Msg("disk_reclaim: heartbeat detection failed")
		return ""
	}
	var bytes int64
	var candidates int
	for _, dom := range rep.Domains {
		if res, ok := dom.Detail.(mechanic.DiskReclaimResult); ok {
			bytes += res.Bytes
			candidates += res.Candidates
		}
	}
	if candidates == 0 {
		return ""
	}
	log.Warn().
		Int("candidates", candidates).
		Int64("bytes", bytes).
		Msg("disk_reclaim: stale safety/undo artifacts are reclaimable; run `roboticus mechanic --repair` to reclaim (prompt-first; heartbeat does not delete)")
	return fmt.Sprintf("%s across %d artifact(s)", mechanic.HumanizeReclaimBytes(bytes), candidates)
}

// reportWorkspaceDetritusAvailable runs the propose-only workspace domain against
// the daemon's effective agent workspace and returns a short count summary when
// unambiguous mechanical detritus is present. It is REPORT-ONLY: prompt-first
// forbids the heartbeat from MOVING the operator's files, so this never mutates —
// it logs a nudge and returns a count for the maintenance task message. The
// risk-tiered choke point in RunMechanic (Apply=false) is what guarantees the
// propose-tier workspace domain is not applied here. An empty workspace path
// (embedded/test boot) or a clean workspace returns "".
func (d *Daemon) reportWorkspaceDetritusAvailable(ctx context.Context) string {
	root := strings.TrimSpace(d.cfg.Agent.Workspace)
	if root == "" {
		return ""
	}
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{
		WorkspaceRoot:      root,
		WorkspaceVaultRoot: strings.TrimSpace(d.cfg.Obsidian.VaultPath),
		WorkspaceJudge:     d.maintenanceWorkspaceJudge(),
	}, mechanic.Options{
		Domains: []string{mechanic.DomainWorkspace},
		Apply:   false,
	})
	if err != nil {
		log.Warn().Err(err).Str("workspace", root).Msg("workspace_tidy: heartbeat detection failed")
		return ""
	}
	if errs := rep.Errors(); len(errs) > 0 {
		log.Warn().Err(errs[0]).Str("workspace", root).Msg("workspace_tidy: heartbeat detection failed")
		return ""
	}
	var count int
	for _, dom := range rep.Domains {
		if dom.Domain == mechanic.DomainWorkspace {
			count = len(dom.Proposed)
		}
	}
	if count == 0 {
		return ""
	}
	log.Warn().
		Int("count", count).
		Str("workspace", root).
		Msg("workspace_tidy: unambiguous detritus found; run `roboticus mechanic repair` to quarantine (prompt-first; heartbeat does not move files)")
	return fmt.Sprintf("%d", count)
}

// reportPluginsSkillsAvailable runs the propose-only plugins-skills domain
// against the daemon's effective config + store and returns a short count summary
// when dead plugins or stale skills are reconcilable. REPORT-ONLY: prompt-first
// forbids the heartbeat from quarantining plugins or retiring skills, so this
// never mutates — it logs a nudge and returns a count for the maintenance task
// message. The risk-tiered choke point in RunMechanic (Apply=false) guarantees
// the propose-tier domain is not applied here. Returns "" when nothing is found.
func (d *Daemon) reportPluginsSkillsAvailable(ctx context.Context) string {
	if d.store == nil {
		return ""
	}
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{Store: d.store, Config: d.cfg}, mechanic.Options{
		Domains: []string{mechanic.DomainPluginsSkills},
		Apply:   false,
	})
	if err != nil {
		log.Warn().Err(err).Msg("plugins_skills: heartbeat detection failed")
		return ""
	}
	if errs := rep.Errors(); len(errs) > 0 {
		log.Warn().Err(errs[0]).Msg("plugins_skills: heartbeat detection failed")
		return ""
	}
	var count int
	for _, dom := range rep.Domains {
		if dom.Domain == mechanic.DomainPluginsSkills {
			count = len(dom.Proposed)
		}
	}
	if count == 0 {
		return ""
	}
	log.Warn().
		Int("count", count).
		Msg("plugins_skills: dead plugins or stale skills found; run `roboticus mechanic repair` to reconcile (prompt-first; heartbeat does not act)")
	return fmt.Sprintf("%d", count)
}

// reportSecurityFindingsAvailable runs the security domain against the daemon's
// effective config and returns a short count summary when posture findings
// exist. REPORT-ONLY on the HEARTBEAT by the runner's risk-tiered choke point: the
// security domain is TierProposeOnly, so with Apply=false it writes NOTHING here.
// The domain itself is not report-only - on an operator-confirmed
// `roboticus mechanic repair` it applies the safe posture repairs (normalize,
// tighten, enable) through the backup-first config writer, leaving MANUAL findings
// for review. The heartbeat is the choke point, not the capability. Returns "" when none.
func (d *Daemon) reportSecurityFindingsAvailable(ctx context.Context) string {
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{Config: d.cfg, ConfigPath: d.configPath}, mechanic.Options{
		Domains: []string{mechanic.DomainSecurity},
		Apply:   false,
	})
	if err != nil {
		log.Warn().Err(err).Msg("security_audit: heartbeat detection failed")
		return ""
	}
	if errs := rep.Errors(); len(errs) > 0 {
		log.Warn().Err(errs[0]).Msg("security_audit: heartbeat detection failed")
		return ""
	}
	var count int
	for _, dom := range rep.Domains {
		if dom.Domain == mechanic.DomainSecurity {
			count = len(dom.Proposed)
		}
	}
	if count == 0 {
		return ""
	}
	log.Warn().
		Int("count", count).
		Msg("security_audit: posture findings detected; run `roboticus mechanic repair` to review and apply (prompt-first, backup-first; safe posture repairs are applied on your confirmation, findings needing judgement are left for you)")
	return fmt.Sprintf("%d", count)
}

func (d *Daemon) runMaintenanceHeartbeat(ctx context.Context) {
	d.runHeartbeatLoop(ctx, d.newMaintenanceHeartbeat, func(intervals schedule.DomainIntervals) {
		log.Info().Dur("interval", intervals.Memory).Msg("maintenance heartbeat started")
	})
}

// reportScratchpadAvailable runs the scratchpad lifecycle domain in PROPOSE mode and returns a short
// summary of the stuck states it found.
//
// This hook is the fix for the domain having been daemon-invisible (#349). It was implemented,
// wired into the CLI, and listed in ReportableDomains, but nothing in the daemon ever invoked it, so
// for any operator who never ran `roboticus mechanic check` the entire detection half of the
// scratchpad lifecycle did not exist: pads orphaned by a deleted session are immortal (the expiry
// sweep joins sessions, so no join means no expiry), and the archived backlog grows without bound.
//
// The distiller is supplied so the same pass can route durable value out of archived pads, which is
// what d.maintenanceScratchpadDistiller was written for. It returns nil when the local route is
// unavailable, and the domain still DETECTS the backlog in that case rather than going quiet.
//
// REPORT-ONLY: the repairs move and delete rows, so prompt-first forbids the heartbeat from acting
// (Apply=false is the choke point); the operator applies via `roboticus mechanic repair`.
func (d *Daemon) reportScratchpadAvailable(ctx context.Context) string {
	if d.store == nil || d.cfg == nil {
		return ""
	}
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{
		Store:               d.store,
		Config:              d.cfg,
		ConfigPath:          d.configPath,
		ScratchpadDistiller: d.maintenanceScratchpadDistiller(),
	}, mechanic.Options{
		Domains: domainsFor(hookScratchpadReport),
		Apply:   false,
	})
	if err != nil {
		log.Warn().Err(err).Msg("scratchpad: heartbeat lifecycle detection failed")
		return ""
	}
	if errs := rep.Errors(); len(errs) > 0 {
		log.Warn().Err(errs[0]).Msg("scratchpad: heartbeat lifecycle detection failed")
		return ""
	}
	for _, dom := range rep.Domains {
		// The drift domain REPAIRED rather than proposed (it is TierAutoApply): report what it
		// actually did, so an operator can see the heartbeat correcting drift instead of finding
		// counts that quietly stopped growing for no visible reason.
		if drift, ok := dom.Detail.(mechanic.ScratchpadDriftAnalysis); ok {
			if n := drift.OrphanedArchived + drift.StrandedArchived; n > 0 {
				log.Info().
					Int("orphaned_archived", drift.OrphanedArchived).
					Int("stranded_archived", drift.StrandedArchived).
					Msg("scratchpad: archived drifted pads (moved to scratchpad_archive, nothing deleted)")
			}
			continue
		}
		analysis, ok := dom.Detail.(mechanic.ScratchpadAnalysis)
		if !ok {
			continue
		}
		// Only the STUCK states are reported. A healthy pad population is not news, and a
		// heartbeat line that appears every tick regardless of state is one an operator learns
		// to skip -- which makes it worse than silence.
		var parts []string
		for _, f := range []struct {
			label string
			n     int
		}{
			{"orphaned", analysis.OrphanedLivePads},
			{"stranded", analysis.StrandedLivePads},
			{"undistilled", analysis.UndistilledBacklog},
			{"reclaimable_husks", analysis.ReclaimableHusks},
			{"malformed_tags", analysis.MalformedTagPads},
		} {
			if f.n > 0 {
				parts = append(parts, fmt.Sprintf("%s=%d", f.label, f.n))
			}
		}
		if len(parts) == 0 {
			return ""
		}
		log.Warn().
			Int("orphaned", analysis.OrphanedLivePads).
			Int("stranded", analysis.StrandedLivePads).
			Int("undistilled_backlog", analysis.UndistilledBacklog).
			Int("reclaimable_husks", analysis.ReclaimableHusks).
			Int("malformed_tag_pads", analysis.MalformedTagPads).
			Int("archive_retention_days", analysis.ArchiveRetentionDay).
			Msg("scratchpad: stuck lifecycle state found; run `roboticus mechanic repair` to repair (prompt-first; the heartbeat does not move or delete rows)")
		return strings.Join(parts, ",")
	}
	return ""
}
