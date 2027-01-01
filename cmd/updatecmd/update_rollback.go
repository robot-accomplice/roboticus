package updatecmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/db"
)

// performUpdateRollback restores roboticus.prev and (if a migration advanced schema_version) the
// pre-update verified DB snapshot, then restarts and re-verifies health. If restore
// verification fails, the service is stopped so no broken state keeps serving.
func performUpdateRollback(ctx context.Context, rec updateRollbackRecord, baseURL, apiKey string, restartService bool) error {
	if rec.PrevBinaryPath == "" || rec.ExecPath == "" {
		return fmt.Errorf("rollback record missing binary paths")
	}
	if _, err := os.Stat(rec.PrevBinaryPath); err != nil {
		return fmt.Errorf("previous binary %s not found: %w", rec.PrevBinaryPath, err)
	}

	stagePath := filepath.Join(filepath.Dir(rec.ExecPath), ".roboticus-rollback-staging")
	if err := copyFile(rec.PrevBinaryPath, stagePath); err != nil {
		return fmt.Errorf("stage rollback binary: %w", err)
	}
	if err := os.Chmod(stagePath, 0o755); err != nil {
		_ = os.Remove(stagePath)
		return fmt.Errorf("chmod rollback binary: %w", err)
	}
	if err := replaceRunningBinary(stagePath, rec.ExecPath); err != nil {
		_ = os.Remove(stagePath)
		return fmt.Errorf("restore previous binary: %w", err)
	}
	ensureBinaryLaunchable(rec.ExecPath)
	logUpdateStep("rollback_binary", "ok", rec.TargetVersion, rec.PreviousVersion, rec.PrevBinaryPath)

	// Restore DB snapshot if a migration advanced the schema version above PreSchemaVer.
	if rec.DBSnapshotPath != "" && rec.DBPath != "" && shouldRestoreDBSnapshot(rec) {
		if err := restoreDatabaseSnapshot(rec.DBSnapshotPath, rec.DBPath); err != nil {
			logUpdateStep("rollback_db", "error", rec.TargetVersion, rec.PreviousVersion, err.Error())
			if restartService {
				_ = updateStopServiceFunc(ctx, rec.ExecPath)
			}
			return fmt.Errorf("restore database snapshot failed (service stopped): %w", err)
		}
		logUpdateStep("rollback_db", "ok", rec.TargetVersion, rec.PreviousVersion, rec.DBSnapshotPath)
	}

	if !restartService {
		return nil
	}
	if err := updateRestartServiceFunc(ctx, rec.ExecPath); err != nil {
		_ = updateStopServiceFunc(ctx, rec.ExecPath)
		logUpdateStep("rollback_verify", "error", rec.TargetVersion, rec.PreviousVersion, err.Error())
		return fmt.Errorf("rollback restart failed (service stopped): %w", err)
	}
	if err := verifyPostUpdateHealth(ctx, baseURL, apiKey, rec.PreviousVersion, updateHealthWait, updateHealthPoll); err != nil {
		_ = updateStopServiceFunc(ctx, rec.ExecPath)
		logUpdateStep("rollback_verify", "error", rec.TargetVersion, rec.PreviousVersion, err.Error())
		return fmt.Errorf("rollback health verification failed (service left stopped): %w", err)
	}
	logUpdateStep("rollback_verify", "ok", rec.TargetVersion, rec.PreviousVersion, "")
	return nil
}

func shouldRestoreDBSnapshot(rec updateRollbackRecord) bool {
	if rec.PreSchemaVer <= 0 {
		return false
	}
	db.SetAllowNewerSchema(true)
	defer db.SetAllowNewerSchema(false)
	store, err := db.Open(rec.DBPath)
	if err != nil {
		// If the current DB cannot even open, restoring the verified pre-update snapshot is safer.
		return true
	}
	defer func() { _ = store.Close() }()
	curVer, err := store.CurrentSchemaVersion()
	if err != nil {
		return true
	}
	return curVer > rec.PreSchemaVer
}

func restoreDatabaseSnapshot(snapshotPath, dbPath string) error {
	if _, err := os.Stat(snapshotPath); err != nil {
		return fmt.Errorf("snapshot %s missing: %w", snapshotPath, err)
	}
	tmp := dbPath + ".restore.tmp"
	if err := copyFile(snapshotPath, tmp); err != nil {
		return fmt.Errorf("copy snapshot: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("chmod restored db: %w", err)
	}
	// Remove stale WAL/SHM sidecars before swapping the SQLite file in place.
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := os.Rename(tmp, dbPath); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename restored db: %w", err)
	}
	return nil
}

// runSafeBinarySwap orchestrates the KOP-319 unattended update sequence:
// pre-update verified DB snapshot -> drain in-flight turns -> backup roboticus.prev ->
// download/verify/swap binary -> restart & health gate (auto-rollback on failure).
func runSafeBinarySwap(ctx context.Context, opts updateAllOptions, rel LatestRelease, configPath, targetVersion string) error {
	fromVer := opts.CurrentVersion

	// Step 1: Verified pre-update database snapshot.
	dbPath, snapPath, preSchemaVer, err := takePreUpdateDBSnapshot(ctx, configPath)
	if err != nil {
		logUpdateStep("db_snapshot", "error", fromVer, targetVersion, err.Error())
		return err
	}
	if snapPath != "" {
		cmdutil.PrintStep("Database snapshot verified: %s (schema v%d)", snapPath, preSchemaVer)
		logUpdateStep("db_snapshot", "ok", fromVer, targetVersion, snapPath)
	} else {
		logUpdateStep("db_snapshot", "skipped", fromVer, targetVersion, "no existing database")
	}

	// Step 2: Drain running turns before swapping the binary.
	baseURL, apiKey := updateDaemonEndpointFunc(configPath)
	daemonRunning, err := drainRunningTurns(ctx, baseURL, apiKey, opts.ForceDrain, updateDrainWait, updateDrainPoll)
	if err != nil {
		logUpdateStep("drain", "error", fromVer, targetVersion, err.Error())
		return err
	}
	if daemonRunning {
		logUpdateStep("drain", "ok", fromVer, targetVersion, "0 in-flight turns")
	} else {
		logUpdateStep("drain", "skipped", fromVer, targetVersion, "daemon not running")
	}

	// Step 3: Preserve previous binary as roboticus.prev and record rollback metadata.
	execPath, err := updateExecPathFunc()
	if err != nil {
		logUpdateStep("backup_binary", "error", fromVer, targetVersion, err.Error())
		return err
	}
	prevPath, err := backupCurrentBinary(execPath)
	if err != nil {
		logUpdateStep("backup_binary", "error", fromVer, targetVersion, err.Error())
		return err
	}
	rec := updateRollbackRecord{
		PreviousVersion: fromVer,
		TargetVersion:   targetVersion,
		ExecPath:        execPath,
		PrevBinaryPath:  prevPath,
		DBPath:          dbPath,
		DBSnapshotPath:  snapPath,
		PreSchemaVer:    preSchemaVer,
		CreatedAt:       nowRFC3339(),
	}
	if err := saveRollbackRecord(rec); err != nil {
		logUpdateStep("backup_binary", "error", fromVer, targetVersion, err.Error())
		return err
	}
	logUpdateStep("backup_binary", "ok", fromVer, targetVersion, prevPath)

	// Step 4: Download, verify checksum, and atomically swap binary.
	if err := updateBinaryFunc(ctx, rel, opts.Yes); err != nil {
		logUpdateStep("swap_binary", "error", fromVer, targetVersion, err.Error())
		return err
	}
	logUpdateStep("swap_binary", "ok", fromVer, targetVersion, execPath)

	// Step 5: If a daemon was running, restart it and enforce the post-update health gate.
	if !daemonRunning {
		logUpdateStep("health_gate", "skipped", fromVer, targetVersion, "daemon not running")
		return nil
	}
	if err := updateRestartServiceFunc(ctx, execPath); err != nil {
		logUpdateStep("health_gate", "error", fromVer, targetVersion, err.Error())
		rbErr := performUpdateRollback(ctx, rec, baseURL, apiKey, true)
		if rbErr != nil {
			return fmt.Errorf("post-update restart failed (%v) and rollback failed: %w", err, rbErr)
		}
		return fmt.Errorf("post-update restart failed; rolled back to %s: %w", fromVer, err)
	}
	if err := verifyPostUpdateHealth(ctx, baseURL, apiKey, targetVersion, updateHealthWait, updateHealthPoll); err != nil {
		logUpdateStep("health_gate", "error", fromVer, targetVersion, err.Error())
		cmdutil.PrintWarn("Post-update health gate failed (%v); rolling back to %s", err, fromVer)
		rbErr := performUpdateRollback(ctx, rec, baseURL, apiKey, true)
		if rbErr != nil {
			return fmt.Errorf("post-update health gate failed (%v) and rollback failed: %w", err, rbErr)
		}
		return fmt.Errorf("post-update health gate failed; rolled back to %s: %w", fromVer, err)
	}
	logUpdateStep("health_gate", "ok", fromVer, targetVersion, targetVersion)
	return nil
}

func printDryRunPlan(out io.Writer, opts updateAllOptions, rel LatestRelease, upToDate bool, configPath string) {
	execPath, _ := updateExecPathFunc()
	dbPath := resolveDatabasePathFromConfig(configPath)
	baseURL, _ := updateDaemonEndpointFunc(configPath)
	target := normalizeVersion(rel.TagName)
	_, _ = fmt.Fprintf(out, "Dry run: no files, database, or service state will be modified.\n")
	_, _ = fmt.Fprintf(out, "  1. Resolve target release: %s -> %s (up_to_date=%v, binary_schema=v%d)\n", opts.CurrentVersion, target, upToDate, db.MaxEmbeddedSchemaVersion())
	_, _ = fmt.Fprintf(out, "  2. Take verified database snapshot of %s\n", dbPath)
	_, _ = fmt.Fprintf(out, "  3. Drain in-flight turns via %s/inflight (timeout %s)\n", baseURL, updateDrainWait)
	_, _ = fmt.Fprintf(out, "  4. Backup current binary %s to %s.prev and write %s\n", execPath, execPath, rollbackRecordPath())
	_, _ = fmt.Fprintf(out, "  5. Download, verify SHA256SUMS.txt, and atomically replace %s\n", execPath)
	_, _ = fmt.Fprintf(out, "  6. Restart running daemon and verify /health + Store.Ready + version %s (timeout %s); auto-rollback on failure\n", target, updateHealthWait)
	_, _ = fmt.Fprintf(out, "  7. Refresh content packs and run post-update maintenance\n")
}

var updateRollbackCmd = &cobra.Command{
	Use:   "rollback",
	Short: "Restore the previous roboticus binary (roboticus.prev) and pre-update database snapshot if needed",
	RunE: func(cmd *cobra.Command, args []string) error {
		rec, err := loadRollbackRecord()
		if err != nil {
			return err
		}
		configPath := cmdutil.EffectiveConfigPath()
		baseURL, apiKey := updateDaemonEndpointFunc(configPath)
		_, daemonRunning, _ := fetchInFlightTurns(cmd.Context(), baseURL, apiKey)
		cmdutil.PrintSection("Roboticus Rollback")
		cmdutil.PrintStep("Restoring %s -> %s", rec.TargetVersion, rec.PreviousVersion)
		if err := performUpdateRollback(cmd.Context(), rec, baseURL, apiKey, daemonRunning); err != nil {
			return err
		}
		cmdutil.PrintOK("Rolled back to %s", rec.PreviousVersion)
		return nil
	},
}

// updateProvidersCmd exposes the provider pack update as a standalone
// command. Invoking this command directly is itself the explicit refresh
// signal (the user is going out of their way to ask for the pack), so
// applyProvidersUpdate is called with refreshConfig=true. The standalone
// path is the documented escape hatch for users who want to overwrite
// their local providers.toml without re-running a binary upgrade.
var updateProvidersCmd = &cobra.Command{
	Use:   "providers",
	Short: "Refresh provider pack from registry (overwrites local providers.toml)",
	RunE: func(cmd *cobra.Command, args []string) error {
		configPath := cmdutil.EffectiveConfigPath()
		registryURL := ResolveRegistryURL(configPath)
		changed, err := applyProvidersUpdate(cmd.Context(), registryURL, configPath, true)
		if err != nil {
			return err
		}
		if !changed {
			fmt.Println("Provider pack already up to date.")
		} else {
			fmt.Println("Provider pack updated successfully.")
		}
		return nil
	},
}

// updateSkillsCmd exposes the skills update as a standalone command.
// Same explicit-refresh semantics as updateProvidersCmd.
var updateSkillsCmd = &cobra.Command{
	Use:   "skills",
	Short: "Refresh skills from registry (overwrites local skill files)",
	RunE: func(cmd *cobra.Command, args []string) error {
		configPath := cmdutil.EffectiveConfigPath()
		registryURL := ResolveRegistryURL(configPath)
		changed, err := applySkillsUpdate(cmd.Context(), registryURL, configPath, true)
		if err != nil {
			return err
		}
		if !changed {
			fmt.Println("Skills already up to date.")
		} else {
			fmt.Println("Skills updated successfully.")
		}
		return nil
	},
}
