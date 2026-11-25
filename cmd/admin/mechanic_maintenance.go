package admin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"

	"kopos/cmd/internal/cmdutil"
	"kopos/internal/core"
	"kopos/internal/daemoncontrol"
	"kopos/internal/db"
	"kopos/internal/mechanic"
)

// maintenanceRequestTimeout bounds the CLI's wait for a daemon-routed
// maintenance op. Maintenance is the slowest mechanic step (integrity check,
// FTS rebuild, prune, incremental vacuum, plus full hygiene), so this is set
// well above the 90s server idle window to avoid the client abandoning a still
// running op.
const maintenanceRequestTimeout = 10 * time.Minute

// mechanicDaemonEndpoint resolves the running daemon's gateway URL the same way
// the circuit control command does: an explicit gateway.url override, else the
// configured server bind/port.
func mechanicDaemonEndpoint(cfg core.Config) string {
	if endpoint := strings.TrimSpace(viper.GetString("gateway.url")); endpoint != "" {
		return endpoint
	}
	bind := strings.TrimSpace(cfg.Server.Bind)
	if bind == "" || bind == "0.0.0.0" || bind == "::" {
		bind = "127.0.0.1"
	}
	port := cfg.Server.Port
	if port == 0 {
		port = core.DefaultServerPort
	}
	return fmt.Sprintf("http://%s:%d", bind, port)
}

// runConsolidatedMaintenance runs the folded-in defrag database maintenance
// (snapshot-safe integrity check, FTS rebuild, stale-data prune, vacuum). When
// the daemon is running it routes through the daemon's own connection — avoiding
// a second-process write path that is itself a corruption vector — and uses the
// online-safe incremental vacuum. When no daemon is up it runs locally with a
// full VACUUM.
//
// Returns routedViaDaemon=true when the maintenance ran through the daemon, so
// the caller skips local hygiene writes (the daemon ran them on its own
// connection) and avoids any second-process write while the daemon is up. When
// it ran locally, localRepair carries the shared-routine RepairReport so the
// caller can render hygiene, dead-letters, and the integrity recheck from it
// instead of re-running those steps — the same repair routine the agent
// self-repair tool invokes.
//
// A daemon that answers and refuses the caller (HTTP 401/403) returns an error: the daemon
// is running, so mechanic must abort rather than repair locally from a second process.
func runConsolidatedMaintenance(ctx context.Context, store *db.Store, cfg core.Config, report map[string]any, jsonOut bool) (routedViaDaemon bool, localRepair *mechanic.RepairReport, err error) {
	endpoint := mechanicDaemonEndpoint(cfg)
	// Maintenance runs synchronously on the daemon (RunMaintenance + RunHygiene +
	// incremental vacuum) and can take minutes on a large or contended state.db.
	// This timeout bounds the client's wait for that whole op; it must comfortably
	// exceed the server idle window so the read does not give up before the daemon
	// finishes. The server side keeps the connection alive across the op (the read
	// pump marks the command in-flight so the idle timer re-arms instead of firing
	// the "idle timeout" close frame).
	client := daemoncontrol.Client{Endpoint: endpoint, Timeout: maintenanceRequestTimeout, APIKey: cmdutil.DaemonAPIKey()}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	daemonUp, refused := client.Running(pingCtx)
	cancel()
	if refused != nil {
		// The daemon is running and refused us. A local repair now would write the live
		// database from a second process, so abort the whole repair.
		report["maintenance"] = map[string]any{"status": "refused", "routed_via": "daemon", "detail": refused.Error()}
		return false, nil, fmt.Errorf("repair aborted, no local writes: %w", refused)
	}
	if daemonUp {
		if !jsonOut {
			fmt.Println("  " + core.MaintenanceRoutedPrefix + "Routing maintenance through the running daemon (avoids second-process writes)...")
		}
		var data map[string]any
		var rmErr error
		mechanicStep(jsonOut, "maintenance", func() mechanicRepairAction {
			data, rmErr = client.RunMaintenance(ctx, true)
			if rmErr != nil {
				return mechanicRepairAction{Name: "maintenance", Status: "failed", Detail: rmErr.Error()}
			}
			return mechanicRepairAction{Name: "maintenance", Status: "repaired", Detail: "ran via daemon (fts rebuild, prune, incremental vacuum)"}
		})
		if rmErr != nil {
			report["maintenance"] = map[string]any{"status": "failed", "routed_via": "daemon", "detail": rmErr.Error()}
			return true, nil, nil
		}
		report["maintenance"] = map[string]any{"status": "repaired", "routed_via": "daemon", "report": data["report"]}
		return true, nil, nil
	}

	// No daemon up: run the shared local repair routine (maintenance + hygiene +
	// dead-letter summary + integrity recheck) on this process's own connection.
	// The full VACUUM here is the slowest mechanic step, so it spins.
	var repair mechanic.RepairReport
	var repairErr error
	mechanicStep(jsonOut, "maintenance", func() mechanicRepairAction {
		repair, repairErr = mechanic.RunDatabaseRepair(ctx, store, mechanic.RepairOptions{
			Prune:                   true,
			FullVacuum:              true,
			QuarantineRetentionDays: cfg.Mechanic.QuarantineRetentionDays,
			SessionRetentionDays:    cfg.Sessions.RetentionDays,
			MemoryRetention:         &cfg.Memory.Retention,
		})
		if repairErr != nil {
			return mechanicRepairAction{Name: "maintenance", Status: "failed", Detail: repairErr.Error()}
		}
		rep := repair.Maintenance
		return mechanicRepairAction{
			Name:   "maintenance",
			Status: "repaired",
			Detail: fmt.Sprintf("fts_rebuilt=%v leases_cleared=%d abuse_pruned=%d vacuumed=%v %.2f MB",
				rep.FTSRebuilt, rep.LeasesCleared, rep.AbuseEventsPruned, rep.Vacuumed, rep.SizeMB),
		}
	})
	if repairErr != nil {
		report["maintenance"] = map[string]any{"status": "failed", "routed_via": "local", "detail": repairErr.Error()}
		return false, nil, nil
	}
	report["maintenance"] = map[string]any{"status": "repaired", "routed_via": "local", "report": repair.Maintenance}
	return false, &repair, nil
}

// renderDeadLetterStatus projects the dead-letter queue summary into the
// mechanic --repair report map and console output, preserving the original
// three-way status (failed/needs_manual_action/healthy).
func renderDeadLetterStatus(ctx context.Context, store *db.Store, report map[string]any, status mechanic.DeadLetterStatus, jsonOut bool) {
	if status.Count > 0 {
		detail := fmt.Sprintf("%d dead-letter item(s)", status.Count)
		if status.OldestCreatedAt != "" {
			detail += "; oldest " + status.OldestCreatedAt
		}
		// Prompt-first self-complete (converts the former hard needs_manual_action punt): in
		// an interactive repair, offer to replay the failed deliveries — reset them to pending
		// so the delivery worker retries. Re-arming is reversible and loses no record: a
		// delivery that keeps failing simply dead-letters again after its attempts. Under
		// --json there is no operator to confirm, so it stays a surfaced needs_manual_action.
		if !jsonOut && store != nil && confirmMechanicAction(
			fmt.Sprintf("Replay %d dead-lettered delivery(ies) (reset to pending for retry)?", status.Count),
			"reset status='dead_letter' rows to 'pending' in delivery_queue",
		) {
			replayed, err := db.NewDeliveryRepository(store).ReplayAllDeadLetters(ctx)
			if err != nil {
				report["dead_letters"] = map[string]any{"status": "failed", "count": status.Count, "detail": err.Error()}
				printMechanicAction(mechanicRepairAction{Name: "dead_letters", Status: "failed", Detail: "replay failed: " + err.Error()})
				return
			}
			report["dead_letters"] = map[string]any{"status": "repaired", "replayed": replayed}
			printMechanicAction(mechanicRepairAction{Name: "dead_letters", Status: "repaired", Detail: fmt.Sprintf("replayed %d delivery(ies) to pending for retry", replayed)})
			return
		}
		report["dead_letters"] = map[string]any{"status": "needs_manual_action", "count": status.Count, "oldest_created_at": status.OldestCreatedAt}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "dead_letters", Status: "needs_manual_action", Detail: detail})
		}
		return
	}
	report["dead_letters"] = map[string]any{"status": "healthy", "count": status.Count, "oldest_created_at": status.OldestCreatedAt}
	if !jsonOut {
		printMechanicAction(mechanicRepairAction{Name: "dead_letters", Status: "healthy", Detail: "queue is empty"})
	}
}

// renderHygieneReport projects a db.HygieneReport into the mechanic --repair
// report map and console output, preserving the per-repair keys the JSON
// surface previously emitted (orphan_react_traces, false_capability_denial_memories,
// derived_memory_hygiene, mechanic_quarantine_retention).
func renderHygieneReport(report map[string]any, h db.HygieneReport, retentionDays int, jsonOut bool) {
	if h.OrphanReactTraces > 0 {
		report["orphan_react_traces"] = map[string]any{"status": "repaired", "deleted": h.OrphanReactTraces}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "orphan_react_traces", Status: "repaired", Detail: fmt.Sprintf("deleted %d orphan row(s)", h.OrphanReactTraces)})
		}
	} else {
		report["orphan_react_traces"] = map[string]any{"status": "healthy", "deleted": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "orphan_react_traces", Status: "healthy", Detail: "no orphan rows found"})
		}
	}

	if h.StaledMemories > 0 || h.QuarantinedRows > 0 || h.DeletedFacts > 0 {
		report["false_capability_denial_memories"] = map[string]any{
			"status":           "repaired",
			"staled_rows":      h.StaledMemories,
			"quarantined_rows": h.QuarantinedRows,
			"deleted_facts":    h.DeletedFacts,
			"repair_rationale": "false capability-denial memories are non-reinforcing audit artifacts",
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "false_capability_denial_memories", Status: "repaired", Detail: fmt.Sprintf("quarantined %d row(s); staled %d memory row(s); deleted %d fact row(s)", h.QuarantinedRows, h.StaledMemories, h.DeletedFacts)})
		}
	} else {
		report["false_capability_denial_memories"] = map[string]any{"status": "healthy", "staled_rows": int64(0), "quarantined_rows": int64(0), "deleted_facts": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "false_capability_denial_memories", Status: "healthy", Detail: "no active false capability-denial rows found"})
		}
	}

	if h.VolatileToolEventStaled > 0 || h.VolatileToolEventQuarantined > 0 {
		report["volatile_tool_event_memories"] = map[string]any{
			"status":           "repaired",
			"staled_rows":      h.VolatileToolEventStaled,
			"quarantined_rows": h.VolatileToolEventQuarantined,
			"repair_rationale": "tool-event memories recording one-time mutations, failures, or transport noise are not durable knowledge and resurface as stale facts",
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "volatile_tool_event_memories", Status: "repaired", Detail: fmt.Sprintf("quarantined %d row(s); staled %d memory row(s)", h.VolatileToolEventQuarantined, h.VolatileToolEventStaled)})
		}
	} else {
		report["volatile_tool_event_memories"] = map[string]any{"status": "healthy", "staled_rows": int64(0), "quarantined_rows": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "volatile_tool_event_memories", Status: "healthy", Detail: "no active volatile tool-event rows found"})
		}
	}

	if h.InactiveIndexRows > 0 || h.InactiveFTSRows > 0 || h.InactiveEmbeddingRows > 0 {
		report["derived_memory_hygiene"] = map[string]any{
			"status":                    "repaired",
			"deleted_memory_index_rows": h.InactiveIndexRows,
			"deleted_memory_fts_rows":   h.InactiveFTSRows,
			"deleted_embedding_rows":    h.InactiveEmbeddingRows,
			"repair_rationale":          "derived memory rows (index, FTS, and the embeddings vector index) must not outlive active source memory state, or stale content resurfaces via search/recall",
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "derived_memory_hygiene", Status: "repaired", Detail: fmt.Sprintf("deleted %d index row(s); %d FTS row(s); %d embedding row(s)", h.InactiveIndexRows, h.InactiveFTSRows, h.InactiveEmbeddingRows)})
		}
	} else {
		report["derived_memory_hygiene"] = map[string]any{"status": "healthy", "deleted_memory_index_rows": int64(0), "deleted_memory_fts_rows": int64(0), "deleted_embedding_rows": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "derived_memory_hygiene", Status: "healthy", Detail: "no stale derived memory rows found"})
		}
	}

	if h.PurgedQuarantine > 0 {
		report[mechanicQuarantineRetentionAction] = map[string]any{"status": "repaired", "purged_rows": h.PurgedQuarantine, "retention_days": retentionDays}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: mechanicQuarantineRetentionAction, Status: "repaired", Detail: fmt.Sprintf("purged %d expired quarantine row(s)", h.PurgedQuarantine)})
		}
	} else {
		report[mechanicQuarantineRetentionAction] = map[string]any{"status": "healthy", "purged_rows": int64(0), "retention_days": retentionDays}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: mechanicQuarantineRetentionAction, Status: "healthy", Detail: "no expired quarantine rows found"})
		}
	}

	if h.SchemaTablesRegistered > 0 || h.SchemaRowCountsFixed > 0 || h.SchemaStaleEntries > 0 {
		report["schema_registry_reconcile"] = map[string]any{
			"status":            "repaired",
			"tables_registered": h.SchemaTablesRegistered,
			"row_counts_fixed":  h.SchemaRowCountsFixed,
			"stale_entries":     h.SchemaStaleEntries,
			"repair_rationale":  "the hippocampus schema registry is the trust anchor; drift makes the agent reason about tables/row-counts that do not match reality",
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "schema_registry_reconcile", Status: "repaired", Detail: fmt.Sprintf("registered %d table(s); corrected %d row-count(s); pruned %d stale entry(ies)", h.SchemaTablesRegistered, h.SchemaRowCountsFixed, h.SchemaStaleEntries)})
		}
	} else {
		report["schema_registry_reconcile"] = map[string]any{"status": "healthy", "tables_registered": int64(0), "row_counts_fixed": int64(0), "stale_entries": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "schema_registry_reconcile", Status: "healthy", Detail: "schema registry already consistent"})
		}
	}

	if h.ForeignIdentityResiduePurged > 0 {
		report["foreign_identity_residue"] = map[string]any{
			"status":           "repaired",
			"purged_rows":      h.ForeignIdentityResiduePurged,
			"repair_rationale": "prior-Postgres 'pg:' identity keys describe tables/data/personas absent here and are an active hallucination source",
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "foreign_identity_residue", Status: "repaired", Detail: fmt.Sprintf("quarantined+purged %d foreign-identity key(s)", h.ForeignIdentityResiduePurged)})
		}
	} else {
		report["foreign_identity_residue"] = map[string]any{"status": "healthy", "purged_rows": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "foreign_identity_residue", Status: "healthy", Detail: "no foreign-identity residue found"})
		}
	}

	if h.MisclassifiedFinancialEvents > 0 {
		report["misclassified_financial_events"] = map[string]any{
			"status":           "repaired",
			"retagged_rows":    h.MisclassifiedFinancialEvents,
			"repair_rationale": "episodic rows tagged financial_event whose content carries no financial marker were miscategorized (coding answers, capability blurbs, guard rejections)",
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "misclassified_financial_events", Status: "repaired", Detail: fmt.Sprintf("quarantined+re-tagged %d misclassified row(s)", h.MisclassifiedFinancialEvents)})
		}
	} else {
		report["misclassified_financial_events"] = map[string]any{"status": "healthy", "retagged_rows": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "misclassified_financial_events", Status: "healthy", Detail: "no misclassified financial_event rows found"})
		}
	}

	if h.GarbageKnowledgeFacts > 0 {
		report["garbage_knowledge_facts"] = map[string]any{
			"status":           "repaired",
			"quarantined_rows": h.GarbageKnowledgeFacts,
			"repair_rationale": "fragment-shaped triples (non-entity subject, generic relation, default confidence) are extraction debris from response prose, not graph facts",
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "garbage_knowledge_facts", Status: "repaired", Detail: fmt.Sprintf("quarantined %d fragment triple(s)", h.GarbageKnowledgeFacts)})
		}
	} else {
		report["garbage_knowledge_facts"] = map[string]any{"status": "healthy", "quarantined_rows": int64(0)}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "garbage_knowledge_facts", Status: "healthy", Detail: "no fragment-shaped knowledge facts found"})
		}
	}
}
