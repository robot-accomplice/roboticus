package admin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"

	"roboticus/internal/core"
	"roboticus/internal/daemoncontrol"
	"roboticus/internal/db"
	"roboticus/internal/mechanic"
)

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
func runConsolidatedMaintenance(ctx context.Context, store *db.Store, cfg core.Config, report map[string]any, jsonOut bool) (routedViaDaemon bool, localRepair *mechanic.RepairReport) {
	endpoint := mechanicDaemonEndpoint(cfg)
	client := daemoncontrol.Client{Endpoint: endpoint, Timeout: 60 * time.Second}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	daemonUp := endpoint != "" && client.Ping(pingCtx) == nil
	cancel()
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
			return true, nil
		}
		report["maintenance"] = map[string]any{"status": "repaired", "routed_via": "daemon", "report": data["report"]}
		return true, nil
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
		return false, nil
	}
	report["maintenance"] = map[string]any{"status": "repaired", "routed_via": "local", "report": repair.Maintenance}
	return false, &repair
}

// renderDeadLetterStatus projects the dead-letter queue summary into the
// mechanic --repair report map and console output, preserving the original
// three-way status (failed/needs_manual_action/healthy).
func renderDeadLetterStatus(report map[string]any, status mechanic.DeadLetterStatus, jsonOut bool) {
	if status.Count > 0 {
		detail := fmt.Sprintf("%d dead-letter item(s)", status.Count)
		if status.OldestCreatedAt != "" {
			detail += "; oldest " + status.OldestCreatedAt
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
}
