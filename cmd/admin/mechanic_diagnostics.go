// Code organization: part of package admin, split from mechanic.go (~500-line cap).
package admin

import (
	"context"
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/cmd/updatecmd"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/mechanic"
)

// runMechanicDiagnostics records the schema version, table row counts, and the
// initial integrity check into report. Read-only. Extracted from runMechanic
// (~120-line cap).
func runMechanicDiagnostics(ctx context.Context, store *db.Store, report map[string]any, jsonOut bool) {
	// Schema version.
	var version int
	if err := store.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_version`).Scan(&version); err == nil {
		report["schema_version"] = version
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "schema_version", Status: "healthy", Detail: fmt.Sprintf("%d", version)})
		}
	}

	// Table row counts.
	if !jsonOut {
		printMechanicSection("Table row counts")
	}
	rowCounts := map[string]any{}
	for _, t := range MemoryTypes {
		// Each COUNT(*) can block on a large table, so render it under a
		// spinner. work() runs regardless of jsonOut to populate rowCounts.
		mechanicStep(jsonOut, t, func() mechanicRepairAction {
			var count int
			query := fmt.Sprintf(`SELECT COUNT(*) FROM %s`, t) // table names are static constants
			if err := store.QueryRowContext(ctx, query).Scan(&count); err != nil {
				rowCounts[t] = map[string]string{"error": err.Error()}
				return mechanicRepairAction{Name: t, Status: "failed", Detail: err.Error()}
			}
			rowCounts[t] = count
			return mechanicRepairAction{Name: t, Status: "healthy", Detail: fmt.Sprintf("%d row(s)", count)}
		})
	}
	report["table_counts"] = rowCounts

	// Always run integrity check. PRAGMA integrity_check scans the whole
	// database, so it spins.
	if !jsonOut {
		printMechanicSection("Integrity check")
	}
	mechanicStep(jsonOut, "database_integrity", func() mechanicRepairAction {
		var integrityResult string
		if err := store.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrityResult); err != nil {
			report["integrity_check"] = map[string]string{"status": "failed", "detail": err.Error()}
			return mechanicRepairAction{Name: "database_integrity", Status: "failed", Detail: err.Error()}
		}
		report["integrity_check"] = map[string]string{"status": integrityResult}
		return mechanicRepairAction{Name: "database_integrity", Status: "healthy", Detail: integrityResult}
	})
}

// runMechanicRepairPhase executes the repair-only side effects: consolidated
// database maintenance, hygiene, dead-letter status, integrity recheck, local
// install layout, toolchain helpers, and install cleanup. Extracted from
// runMechanic (~120-line cap).
func runMechanicRepairPhase(ctx context.Context, store *db.Store, cfg core.Config, report map[string]any, jsonOut bool) error {
	// Consolidated database maintenance (formerly the `defrag` command):
	// snapshot-safe integrity check, FTS rebuild, stale-data prune, vacuum.
	// Routes through the running daemon when it is up (avoids a
	// second-process write path that is itself a corruption vector).
	if !jsonOut {
		printMechanicSection("Database maintenance")
	}
	routedViaDaemon, localRepair, err := runConsolidatedMaintenance(ctx, store, cfg, report, jsonOut)
	if err != nil {
		return err
	}

	if !jsonOut {
		printMechanicSection("Database hygiene")
	}

	// When the maintenance routed through the daemon, the hygiene ran on
	// the daemon's own connection — skip local writes so mechanic never
	// writes to the live database from a second process while it is up.
	// When it ran locally, localRepair carries the shared-routine results
	// (hygiene, dead-letters, integrity recheck already executed there).
	if routedViaDaemon {
		report["hygiene"] = map[string]any{"status": "routed", mechanicDetailRoutedVia: "daemon"}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "hygiene", Status: "healthy", Detail: "ran on the daemon (no second-process writes)"})
		}
	} else if localRepair != nil {
		renderHygieneReport(report, localRepair.Hygiene, cfg.Mechanic.QuarantineRetentionDays, jsonOut)
	}

	// Dead-letter summary and the post-repair integrity recheck are
	// read-only, so they run regardless of routing. In the local path the
	// shared repair routine already computed them; in the daemon-routed
	// path they are direct reads (no second-process write).
	if localRepair != nil {
		renderDeadLetterStatus(ctx, store, report, localRepair.DeadLetters, jsonOut)
	} else {
		deadCount, oldest, deadErr := db.NewRouteQueries(store).DeadLetterSummary(ctx)
		if deadErr != nil {
			report[mechanicCheckDeadLetters] = map[string]any{"status": "failed", "detail": deadErr.Error()}
			if !jsonOut {
				printMechanicAction(mechanicRepairAction{Name: mechanicCheckDeadLetters, Status: "failed", Detail: deadErr.Error()})
			}
		} else {
			renderDeadLetterStatus(ctx, store, report, mechanic.DeadLetterStatus{Count: deadCount, OldestCreatedAt: oldest}, jsonOut)
		}
	}

	// Re-check after repair.
	if !jsonOut {
		printMechanicSection("Integrity recheck")
	}
	if localRepair != nil {
		// fail loud: classify on the disambiguated recheck health, not a hardcoded
		// "healthy". A real fts5/integrity failure must render red; a transient live
		// FTS/WAL read race (already verified clean against a snapshot) renders green
		// with a note instead of a scary checksum-mismatch line.
		recheckStatus := "healthy"
		if !localRepair.IntegrityRecheckHealthy {
			recheckStatus = "failed"
		}
		detail := localRepair.IntegrityRecheck
		if localRepair.IntegrityRecheckTransient {
			detail = "ok (transient live FTS/WAL read race disambiguated against a clean snapshot)"
		}
		report["integrity_recheck"] = map[string]string{"status": recheckStatus, "detail": detail}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "database_integrity", Status: recheckStatus, Detail: detail})
		}
	} else {
		// No precomputed recheck: run the deep recheck live (whole-DB scan with the
		// same transient-race disambiguation), so it spins.
		mechanicStep(jsonOut, "database_integrity", func() mechanicRepairAction {
			rep, err := store.DeepIntegrityRecheck(ctx)
			if err != nil {
				report["integrity_recheck"] = map[string]string{"status": "failed", "detail": err.Error()}
				return mechanicRepairAction{Name: "database_integrity", Status: "failed", Detail: err.Error()}
			}
			status := "healthy"
			if !rep.Healthy {
				status = "failed"
			}
			detail := strings.Join(rep.Lines, "; ")
			if rep.Transient {
				detail = "ok (transient live FTS/WAL read race disambiguated against a clean snapshot)"
			}
			report["integrity_recheck"] = map[string]string{"status": status, "detail": detail}
			return mechanicRepairAction{Name: "database_integrity", Status: status, Detail: detail}
		})
	}

	localActions, localErr := repairLocalInstallLayout(cfg, cmdutil.EffectiveConfigPath(), true)
	report["local_install_layout"] = localActions
	if localErr != nil {
		report["local_install_layout_error"] = localErr.Error()
	}
	if !jsonOut {
		printMechanicSection("Local install layout")
		for _, action := range localActions {
			printMechanicAction(action)
		}
	}

	gpuAction := repairGPUBinary(ctx, cfg)
	report["gpu_binary"] = gpuAction
	if !jsonOut {
		printMechanicSection("GPU runtime")
		printMechanicAction(gpuAction)
	}

	if !jsonOut {
		printMechanicSection("Skills directory alignment")
	}
	resolveSkillsAlignment(cfg, report, jsonOut)

	if !jsonOut {
		printMechanicSection("Capability validation")
	}
	resolveCapabilityValidation(cfg, report, jsonOut)

	toolchainActions := repairToolchainHelpers(ctx, !jsonOut && isInteractiveStdin())
	report["toolchain_helpers"] = toolchainActions
	if !jsonOut {
		printMechanicSection("Toolchain helpers")
		for _, action := range toolchainActions {
			printMechanicAction(action)
		}
	}

	repairSummary, cleanupErr := updatecmd.RunInstallCleanup(ctx, cmdutil.EffectiveConfigPath(), cmdutil.Version)
	report["install_cleanup"] = repairSummary
	if cleanupErr != nil {
		report["install_cleanup_error"] = cleanupErr.Error()
	}
	if !jsonOut {
		printMechanicSection("Install cleanup")
		for _, action := range repairSummary.Actions {
			printMechanicAction(mechanicRepairAction{
				Name:   action.Name,
				Status: mechanicDisplayStatus(action.Status, action.Detail),
				Detail: action.Detail,
			})
		}
	}
	return nil
}
