package admin

import (
	"bufio"
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/cmd/updatecmd"
	"runtime"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

//go:embed mechanic_banner.txt
var mechanicBannerArt string

var MemoryTypes = []string{"sessions", "turns", "episodic_memory", "semantic_memory"}

const (
	falseCapabilityDenialReason    = "false capability denial"
	falseCapabilityDenialDiagnosis = "capability_denial"
	falseCapabilityStateReason     = "false capability denial; non-reinforcing"

	mechanicQuarantineRetentionAction = "mechanic_quarantine_retention"

	mechanicActionNameWidth = 30
)

type mechanicRepairAction struct {
	Name             string `json:"name"`
	Status           string `json:"status"`
	Detail           string `json:"detail"`
	SuggestedCommand string `json:"suggested_command,omitempty"`
}

var mechanicCmd = &cobra.Command{
	Use:   "mechanic",
	Short: "Agent install diagnostics and repair",
	RunE: func(cmd *cobra.Command, args []string) error {
		repair, _ := cmd.Flags().GetBool("repair")

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}

		dbPath := cfg.Database.Path
		if dbPath == "" {
			dbPath = core.DefaultConfig().Database.Path
		}
		jsonOut := viper.GetBool("json")
		report := map[string]any{
			"database_path": dbPath,
			"repair":        repair,
		}
		if !jsonOut {
			printMechanicBanner(repair)
		}

		// Report disk usage.
		if info, statErr := os.Stat(dbPath); statErr == nil {
			report["disk_usage_mb"] = float64(info.Size()) / (1024 * 1024)
			if !jsonOut {
				printMechanicSection("Database summary")
				if configPath := viper.ConfigFileUsed(); configPath != "" {
					printMechanicAction(mechanicRepairAction{Name: "config_file_loaded", Status: "healthy", Detail: configPath})
				}
				printMechanicAction(mechanicRepairAction{Name: "database_path", Status: "healthy", Detail: dbPath})
				printMechanicAction(mechanicRepairAction{Name: "disk_usage", Status: "healthy", Detail: fmt.Sprintf("%.2f MB", report["disk_usage_mb"])})
			}
		} else {
			report["status"] = "database_not_found"
			if jsonOut {
				cmdutil.PrintJSON(report)
			} else {
				printMechanicSection("Database summary")
				printMechanicAction(mechanicRepairAction{Name: "database_path", Status: "failed", Detail: dbPath + " not found"})
			}
			return nil
		}

		restoreLogLevel := suppressMechanicInfoLogs()
		store, err := db.Open(dbPath)
		restoreLogLevel()
		if err != nil {
			return fmt.Errorf("failed to open database: %w", err)
		}
		defer func() { _ = store.Close() }()

		ctx := context.Background()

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
			var count int
			query := fmt.Sprintf(`SELECT COUNT(*) FROM %s`, t) //nolint:gosec // table names are static constants
			if err := store.QueryRowContext(ctx, query).Scan(&count); err == nil {
				rowCounts[t] = count
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: t, Status: "healthy", Detail: fmt.Sprintf("%d row(s)", count)})
				}
			} else {
				rowCounts[t] = map[string]string{"error": err.Error()}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: t, Status: "failed", Detail: err.Error()})
				}
			}
		}
		report["table_counts"] = rowCounts

		// Always run integrity check.
		if !jsonOut {
			printMechanicSection("Integrity check")
		}
		var integrityResult string
		if err := store.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrityResult); err != nil {
			report["integrity_check"] = map[string]string{"status": "failed", "detail": err.Error()}
			if !jsonOut {
				printMechanicAction(mechanicRepairAction{Name: "database_integrity", Status: "failed", Detail: err.Error()})
			}
		} else {
			report["integrity_check"] = map[string]string{"status": integrityResult}
			if !jsonOut {
				printMechanicAction(mechanicRepairAction{Name: "database_integrity", Status: "healthy", Detail: integrityResult})
			}
		}

		if repair {
			// Consolidated database maintenance (formerly the `defrag` command):
			// snapshot-safe integrity check, FTS rebuild, stale-data prune, vacuum.
			// Routes through the running daemon when it is up (avoids a
			// second-process write path that is itself a corruption vector).
			if !jsonOut {
				printMechanicSection("Database maintenance")
			}
			runConsolidatedMaintenance(ctx, store, cfg, report, jsonOut)

			if !jsonOut {
				printMechanicSection("Database hygiene")
			}

			orphaned, orphanErr := repairOrphanReactTraces(ctx, store)
			if orphanErr != nil {
				report["orphan_react_traces"] = map[string]any{"status": "failed", "detail": orphanErr.Error()}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "orphan_react_traces", Status: "failed", Detail: orphanErr.Error()})
				}
			} else if orphaned > 0 {
				report["orphan_react_traces"] = map[string]any{"status": "repaired", "deleted": orphaned}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "orphan_react_traces", Status: "repaired", Detail: fmt.Sprintf("deleted %d orphan row(s)", orphaned)})
				}
			} else {
				report["orphan_react_traces"] = map[string]any{"status": "healthy", "deleted": 0}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "orphan_react_traces", Status: "healthy", Detail: "no orphan rows found"})
				}
			}

			staled, quarantined, deletedFacts, denialErr := repairFalseCapabilityDenialMemoriesWithRetention(ctx, store, cfg.Mechanic.QuarantineRetentionDays)
			if denialErr != nil {
				report["false_capability_denial_memories"] = map[string]any{"status": "failed", "detail": denialErr.Error()}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "false_capability_denial_memories", Status: "failed", Detail: denialErr.Error()})
				}
			} else if staled > 0 || quarantined > 0 || deletedFacts > 0 {
				report["false_capability_denial_memories"] = map[string]any{
					"status":           "repaired",
					"staled_rows":      staled,
					"quarantined_rows": quarantined,
					"deleted_facts":    deletedFacts,
					"repair_rationale": "false capability-denial memories are non-reinforcing audit artifacts",
				}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "false_capability_denial_memories", Status: "repaired", Detail: fmt.Sprintf("quarantined %d row(s); staled %d memory row(s); deleted %d fact row(s)", quarantined, staled, deletedFacts)})
				}
			} else {
				report["false_capability_denial_memories"] = map[string]any{"status": "healthy", "staled_rows": 0, "quarantined_rows": 0, "deleted_facts": 0}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "false_capability_denial_memories", Status: "healthy", Detail: "no active false capability-denial rows found"})
				}
			}

			indexRows, ftsRows, derivedErr := repairInactiveMemoryDerivedRows(ctx, store)
			if derivedErr != nil {
				report["derived_memory_hygiene"] = map[string]any{"status": "failed", "detail": derivedErr.Error()}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "derived_memory_hygiene", Status: "failed", Detail: derivedErr.Error()})
				}
			} else if indexRows > 0 || ftsRows > 0 {
				report["derived_memory_hygiene"] = map[string]any{
					"status":                    "repaired",
					"deleted_memory_index_rows": indexRows,
					"deleted_memory_fts_rows":   ftsRows,
					"repair_rationale":          "derived memory rows must not outlive active source memory state",
				}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "derived_memory_hygiene", Status: "repaired", Detail: fmt.Sprintf("deleted %d index row(s); deleted %d FTS row(s)", indexRows, ftsRows)})
				}
			} else {
				report["derived_memory_hygiene"] = map[string]any{
					"status":                    "healthy",
					"deleted_memory_index_rows": 0,
					"deleted_memory_fts_rows":   0,
				}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "derived_memory_hygiene", Status: "healthy", Detail: "no stale derived memory rows found"})
				}
			}

			purgedQuarantineRows, quarantinePurgeErr := repairMechanicQuarantineRetention(ctx, store, time.Now().UTC())
			if quarantinePurgeErr != nil {
				report[mechanicQuarantineRetentionAction] = map[string]any{"status": "failed", "detail": quarantinePurgeErr.Error()}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: mechanicQuarantineRetentionAction, Status: "failed", Detail: quarantinePurgeErr.Error()})
				}
			} else if purgedQuarantineRows > 0 {
				report[mechanicQuarantineRetentionAction] = map[string]any{
					"status":         "repaired",
					"purged_rows":    purgedQuarantineRows,
					"retention_days": cfg.Mechanic.QuarantineRetentionDays,
				}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: mechanicQuarantineRetentionAction, Status: "repaired", Detail: fmt.Sprintf("purged %d expired quarantine row(s)", purgedQuarantineRows)})
				}
			} else {
				report[mechanicQuarantineRetentionAction] = map[string]any{
					"status":         "healthy",
					"purged_rows":    int64(0),
					"retention_days": cfg.Mechanic.QuarantineRetentionDays,
				}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: mechanicQuarantineRetentionAction, Status: "healthy", Detail: "no expired quarantine rows found"})
				}
			}

			deadCount, oldest, deadErr := db.NewRouteQueries(store).DeadLetterSummary(ctx)
			if deadErr != nil {
				report["dead_letters"] = map[string]any{"status": "failed", "detail": deadErr.Error()}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "dead_letters", Status: "failed", Detail: deadErr.Error()})
				}
			} else if deadCount > 0 {
				detail := fmt.Sprintf("%d dead-letter item(s)", deadCount)
				if oldest != "" {
					detail += "; oldest " + oldest
				}
				report["dead_letters"] = map[string]any{"status": "needs_manual_action", "count": deadCount, "oldest_created_at": oldest}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "dead_letters", Status: "needs_manual_action", Detail: detail})
				}
			} else {
				report["dead_letters"] = map[string]any{"status": "healthy", "count": deadCount, "oldest_created_at": oldest}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "dead_letters", Status: "healthy", Detail: "queue is empty"})
				}
			}

			// Re-check after repair.
			if !jsonOut {
				printMechanicSection("Integrity recheck")
			}
			var result string
			if err := store.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
				report["integrity_recheck"] = map[string]string{"status": "failed", "detail": err.Error()}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "database_integrity", Status: "failed", Detail: err.Error()})
				}
			} else {
				report["integrity_recheck"] = map[string]string{"status": result}
				if !jsonOut {
					printMechanicAction(mechanicRepairAction{Name: "database_integrity", Status: "healthy", Detail: result})
				}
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
		}

		if jsonOut {
			cmdutil.PrintJSON(report)
		}
		return nil
	},
}

func init() {
	mechanicCmd.Flags().Bool("repair", false, "run VACUUM and integrity check")
	mechanicCmd.AddCommand(newCheckCmd(false))
}

func printMechanicBanner(repair bool) {
	theme := mechanicCLITheme()
	fmt.Println()
	printMechanicBannerArt(theme)
	if repair {
		fmt.Printf("  %s\n", theme.CLIMuted("Performing health checks and repairs..."))
	}
	fmt.Println()
}

func printMechanicBannerArt(theme *core.Theme) {
	accent, reset := theme.Accent(), theme.Reset()
	for _, line := range strings.Split(mechanicBannerArt, "\n") {
		if line == "" {
			fmt.Println()
			continue
		}
		fmt.Println(accent + line + reset)
	}
}

func printMechanicSection(title string) {
	fmt.Printf("\n  %s\n\n", mechanicCLITheme().CLISectionTitle(title))
}

func printMechanicAction(action mechanicRepairAction) {
	status := mechanicDisplayStatus(action.Status, action.Detail)
	theme := mechanicCLITheme()
	icon := mechanicStatusIcon(status)
	name := theme.CLIFieldLabel(mechanicActionDisplayName(action.Name), mechanicActionNameWidth)
	value := mechanicStatusText(status) + " " + action.Detail
	fmt.Printf("  %s%s %s\n", icon, name, value)
	if action.SuggestedCommand != "" {
		fmt.Println(theme.CLIFieldLine("    ", "Suggested", action.SuggestedCommand, 12))
	}
}

func mechanicActionDisplayName(name string) string {
	switch name {
	case "false_capability_denial_memories":
		return "capability_denials"
	case mechanicQuarantineRetentionAction:
		return "quarantine_retention"
	default:
		return name
	}
}

func mechanicDisplayStatus(status, detail string) string {
	if status != "skipped" {
		return status
	}
	lower := strings.ToLower(detail)
	if strings.Contains(lower, "exists") ||
		strings.Contains(lower, "already") ||
		strings.Contains(lower, "no stale") ||
		strings.Contains(lower, "no sensitive") ||
		strings.Contains(lower, "permissions already tight") ||
		strings.Contains(lower, "found ") {
		return "healthy"
	}
	return status
}

func mechanicStatusIcon(status string) string {
	theme := mechanicCLITheme()
	switch status {
	case "healthy":
		return theme.IconOk()
	case "repaired":
		return theme.IconGear()
	case "needs_manual_action":
		return core.StatusHalfOpen
	case "failed":
		return core.StatusOpen
	default:
		return core.StatusNeutral
	}
}

func mechanicStatusText(status string) string {
	theme := mechanicCLITheme()
	switch status {
	case "healthy":
		return theme.CLISuccess(status)
	case "repaired":
		return theme.CLIAccent(status)
	case "needs_manual_action":
		return theme.CLIWarn(status)
	case "failed":
		return theme.CLIError(status)
	default:
		return theme.CLIMuted(status)
	}
}

func mechanicCLITheme() *core.Theme {
	return core.ResolveTheme(
		core.ParseColorMode(viper.GetString("color")),
		core.ParseThemeVariant(viper.GetString("theme")),
	)
}

func suppressMechanicInfoLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous <= zerolog.InfoLevel {
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
}

func repairLocalInstallLayout(cfg core.Config, configPath string, repair bool) ([]mechanicRepairAction, error) {
	var actions []mechanicRepairAction
	add := func(name, status, detail string) {
		actions = append(actions, mechanicRepairAction{Name: name, Status: status, Detail: detail})
	}
	if configPath == "" {
		configPath = core.ConfigFilePath()
	}

	requiredDirs := []struct {
		name string
		path string
	}{
		{name: "config_dir", path: core.ConfigDir()},
		{name: "workspace", path: cfg.Agent.Workspace},
		{name: "skills_dir", path: core.SkillsDir(&cfg)},
		{name: "plugins", path: cfg.Plugins.Dir},
		{name: "logs", path: cfg.Server.LogDir},
		{name: "data_dir", path: filepath.Join(core.InstanceDir(&cfg), "data")},
	}
	for _, required := range requiredDirs {
		name := required.name
		dir := required.path
		if dir == "" {
			add(name, "needs_manual_action", "path is empty in effective configuration")
			continue
		}
		info, err := os.Stat(dir)
		switch {
		case err == nil && info.IsDir():
			add(name, "healthy", dir+" exists")
		case err == nil && !info.IsDir():
			add(name, "needs_manual_action", dir+" exists but is not a directory")
		case os.IsNotExist(err):
			if !repair {
				add(name, "needs_manual_action", dir+" is missing")
				continue
			}
			if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
				add(name, "failed", fmt.Sprintf("create %s: %v", dir, mkErr))
			} else {
				add(name, "repaired", "created "+dir)
			}
		default:
			add(name, "failed", fmt.Sprintf("stat %s: %v", dir, err))
		}
	}

	if _, err := os.Stat(configPath); err == nil {
		add("config_file", "healthy", configPath+" exists")
	} else if os.IsNotExist(err) {
		if !repair {
			add("config_file", "needs_manual_action", configPath+" is missing")
		} else if writeErr := writeDefaultMechanicConfig(configPath); writeErr != nil {
			add("config_file", "failed", writeErr.Error())
		} else {
			add("config_file", "repaired", "created "+configPath)
		}
	} else {
		add("config_file", "failed", fmt.Sprintf("stat %s: %v", configPath, err))
	}

	actions = append(actions, repairSensitiveFilePermissions(cfg, configPath, repair)...)
	return actions, nil
}

func writeDefaultMechanicConfig(configPath string) error {
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return fmt.Errorf("create config parent %s: %w", filepath.Dir(configPath), err)
	}
	data, err := toml.Marshal(core.DefaultConfig())
	if err != nil {
		return fmt.Errorf("marshal default config: %w", err)
	}
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		return fmt.Errorf("write default config %s: %w", configPath, err)
	}
	return nil
}

func repairSensitiveFilePermissions(cfg core.Config, configPath string, repair bool) []mechanicRepairAction {
	if runtime.GOOS == "windows" {
		return []mechanicRepairAction{{Name: "sensitive_file_permissions", Status: "skipped", Detail: "not applicable on Windows"}}
	}

	paths := []string{
		configPath,
		cfg.Database.Path,
		cfg.Wallet.Path,
		filepath.Join(core.ConfigDir(), "wallet.json"),
		filepath.Join(core.ConfigDir(), "keystore.enc"),
		filepath.Join(core.ConfigDir(), "machine-id"),
	}
	seen := make(map[string]struct{}, len(paths))
	var checked, repaired int
	for _, path := range paths {
		if path == "" {
			continue
		}
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() {
			continue
		}
		checked++
		if info.Mode().Perm()&0o077 == 0 {
			continue
		}
		if !repair {
			return []mechanicRepairAction{{
				Name:   "sensitive_file_permissions",
				Status: "needs_manual_action",
				Detail: clean + " has permissions wider than 0600",
			}}
		}
		if err := os.Chmod(clean, 0o600); err != nil {
			return []mechanicRepairAction{{
				Name:   "sensitive_file_permissions",
				Status: "failed",
				Detail: fmt.Sprintf("chmod 0600 %s: %v", clean, err),
			}}
		}
		repaired++
	}
	switch {
	case repaired > 0:
		return []mechanicRepairAction{{
			Name:   "sensitive_file_permissions",
			Status: "repaired",
			Detail: fmt.Sprintf("tightened %d sensitive file permission set(s)", repaired),
		}}
	case checked > 0:
		return []mechanicRepairAction{{
			Name:   "sensitive_file_permissions",
			Status: "healthy",
			Detail: fmt.Sprintf("checked %d sensitive file(s); permissions already tight", checked),
		}}
	default:
		return []mechanicRepairAction{{
			Name:   "sensitive_file_permissions",
			Status: "healthy",
			Detail: "no sensitive files present",
		}}
	}
}

func repairToolchainHelpers(ctx context.Context, prompt bool) []mechanicRepairAction {
	return repairToolchainHelpersWithDeps(ctx, prompt, exec.LookPath, runCommand)
}

func repairToolchainHelpersWithDeps(
	ctx context.Context,
	prompt bool,
	lookPath func(string) (string, error),
	run func(context.Context, string, ...string) ([]byte, error),
) []mechanicRepairAction {
	var actions []mechanicRepairAction
	goPath, err := lookPath("go")
	if err != nil {
		actions = append(actions, mechanicRepairAction{
			Name:             "go_toolchain",
			Status:           "needs_manual_action",
			Detail:           "Go toolchain is required for Go-backed skill/plugin helpers",
			SuggestedCommand: platformGoInstallCommand(),
		})
		return append(actions, mechanicRepairAction{
			Name:             "gosh_scripting_engine",
			Status:           "needs_manual_action",
			Detail:           "gosh cannot be installed until Go is available",
			SuggestedCommand: "go install github.com/drewwalton19216801/gosh@latest",
		})
	}
	actions = append(actions, mechanicRepairAction{
		Name:   "go_toolchain",
		Status: "healthy",
		Detail: "found " + goPath,
	})

	if goshPath, err := lookPath("gosh"); err == nil {
		actions = append(actions, mechanicRepairAction{
			Name:   "gosh_scripting_engine",
			Status: "healthy",
			Detail: "found " + goshPath,
		})
		return actions
	}

	command := goPath + " install github.com/drewwalton19216801/gosh@latest"
	if !prompt || !confirmMechanicAction("Install missing gosh scripting engine?", command) {
		actions = append(actions, mechanicRepairAction{
			Name:             "gosh_scripting_engine",
			Status:           "needs_manual_action",
			Detail:           "gosh is missing; it is used by Go-backed script/plugin workflows",
			SuggestedCommand: command,
		})
		return actions
	}
	output, err := run(ctx, goPath, "install", "github.com/drewwalton19216801/gosh@latest")
	if err != nil {
		actions = append(actions, mechanicRepairAction{
			Name:             "gosh_scripting_engine",
			Status:           "failed",
			Detail:           fmt.Sprintf("install failed: %v: %s", err, strings.TrimSpace(string(output))),
			SuggestedCommand: command,
		})
		return actions
	}
	if goshPath, err := lookPath("gosh"); err == nil {
		actions = append(actions, mechanicRepairAction{
			Name:   "gosh_scripting_engine",
			Status: "repaired",
			Detail: "installed " + goshPath,
		})
		return actions
	}
	actions = append(actions, mechanicRepairAction{
		Name:             "gosh_scripting_engine",
		Status:           "needs_manual_action",
		Detail:           "gosh install completed but the binary is not visible on PATH",
		SuggestedCommand: "add $(go env GOPATH)/bin to PATH, then rerun roboticus mechanic --repair",
	})
	return actions
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func isInteractiveStdin() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func confirmMechanicAction(question, command string) bool {
	fmt.Printf("  %s\n  %s [y/N]: ", question, command)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

func platformGoInstallCommand() string {
	switch runtime.GOOS {
	case "darwin":
		return "brew install go or install from https://go.dev/dl/"
	case "windows":
		return "winget install -e --id GoLang.Go or install from https://go.dev/dl/"
	default:
		return "install Go from https://go.dev/dl/ or your OS package manager"
	}
}

func repairOrphanReactTraces(ctx context.Context, store *db.Store) (int64, error) {
	result, err := store.ExecContext(ctx,
		`DELETE FROM react_traces
		  WHERE pipeline_trace_id NOT IN (SELECT id FROM pipeline_traces)`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func repairFalseCapabilityDenialMemories(ctx context.Context, store *db.Store) (staledRows int64, deletedFacts int64, err error) {
	staledRows, _, deletedFacts, err = repairFalseCapabilityDenialMemoriesWithRetention(ctx, store, core.DefaultMechanicQuarantineRetentionDays)
	return staledRows, deletedFacts, err
}

func repairFalseCapabilityDenialMemoriesWithRetention(ctx context.Context, store *db.Store, retentionDays int) (staledRows int64, quarantinedRows int64, deletedFacts int64, err error) {
	pattern := `%capability%`
	toolPattern := `%tool%`
	browsePattern := `%browse%`
	playwrightPattern := `%playwright%`

	episodicIDs, err := collectFalseCapabilityDenialIDs(ctx, store,
		`SELECT id FROM episodic_memory
		  WHERE memory_state = 'active'
		    AND (lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ?)
		    AND (lower(content) LIKE '%don''t have%' OR lower(content) LIKE '%do not have%' OR lower(content) LIKE '%cannot%' OR lower(content) LIKE '%can''t%' OR lower(content) LIKE '%not available%')`,
		pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	semanticIDs, err := collectFalseCapabilityDenialIDs(ctx, store,
		`SELECT id FROM semantic_memory
		  WHERE memory_state = 'active'
		    AND (lower(value) LIKE ? OR lower(key) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ?)
		    AND (lower(value) LIKE '%don''t have%' OR lower(value) LIKE '%do not have%' OR lower(value) LIKE '%cannot%' OR lower(value) LIKE '%can''t%' OR lower(value) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	factIDs, err := collectFalseCapabilityDenialIDs(ctx, store,
		`SELECT id FROM knowledge_facts
		  WHERE (lower(subject) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(object) LIKE ? OR lower(object) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(subject) LIKE '%don''t have%' OR lower(subject) LIKE '%do not have%' OR lower(subject) LIKE '%cannot%' OR lower(subject) LIKE '%can''t%' OR lower(subject) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}

	quarantinedRows, err = quarantineFalseCapabilityRows(ctx, store, retentionDays, episodicIDs, semanticIDs, factIDs)
	if err != nil {
		return 0, 0, 0, err
	}

	res, err := store.ExecContext(ctx,
		`UPDATE episodic_memory
		    SET memory_state = 'stale',
		        state_reason = ?
		  WHERE memory_state = 'active'
		    AND (lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ?)
		    AND (lower(content) LIKE '%don''t have%' OR lower(content) LIKE '%do not have%' OR lower(content) LIKE '%cannot%' OR lower(content) LIKE '%can''t%' OR lower(content) LIKE '%not available%')`,
		falseCapabilityStateReason, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		staledRows += n
	}

	res, err = store.ExecContext(ctx,
		`UPDATE semantic_memory
		    SET memory_state = 'stale',
		        state_reason = ?
		  WHERE memory_state = 'active'
		    AND (lower(value) LIKE ? OR lower(key) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ?)
		    AND (lower(value) LIKE '%don''t have%' OR lower(value) LIKE '%do not have%' OR lower(value) LIKE '%cannot%' OR lower(value) LIKE '%can''t%' OR lower(value) LIKE '%not available%')`,
		falseCapabilityStateReason, pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return staledRows, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		staledRows += n
	}

	res, err = store.ExecContext(ctx,
		`DELETE FROM knowledge_facts
		  WHERE (lower(subject) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(object) LIKE ? OR lower(object) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(subject) LIKE '%don''t have%' OR lower(subject) LIKE '%do not have%' OR lower(subject) LIKE '%cannot%' OR lower(subject) LIKE '%can''t%' OR lower(subject) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return staledRows, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		deletedFacts = n
	}
	return staledRows, quarantinedRows, deletedFacts, nil
}

func collectFalseCapabilityDenialIDs(ctx context.Context, store *db.Store, query string, args ...any) ([]string, error) {
	rows, err := store.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func quarantineFalseCapabilityRows(ctx context.Context, store *db.Store, retentionDays int, episodicIDs, semanticIDs, factIDs []string) (int64, error) {
	total := int64(0)
	for _, spec := range []struct {
		table string
		ids   []string
	}{
		{table: "episodic_memory", ids: episodicIDs},
		{table: "semantic_memory", ids: semanticIDs},
		{table: "knowledge_facts", ids: factIDs},
	} {
		records, err := store.QuarantineRows(ctx, db.MechanicQuarantineOptions{
			SourceTable:   spec.table,
			SourceIDs:     spec.ids,
			Reason:        falseCapabilityDenialReason,
			Diagnosis:     falseCapabilityDenialDiagnosis,
			RetentionDays: retentionDays,
		})
		if err != nil {
			return total, err
		}
		total += int64(len(records))
	}
	return total, nil
}

func repairInactiveMemoryDerivedRows(ctx context.Context, store *db.Store) (indexRows int64, ftsRows int64, err error) {
	indexResult, err := store.ExecContext(ctx,
		`DELETE FROM memory_index
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_index.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_index.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return 0, 0, err
	}
	if n, countErr := indexResult.RowsAffected(); countErr == nil {
		indexRows = n
	}

	ftsResult, err := store.ExecContext(ctx,
		`DELETE FROM memory_fts
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_fts.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_fts.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return indexRows, 0, err
	}
	if n, countErr := ftsResult.RowsAffected(); countErr == nil {
		ftsRows = n
	}
	return indexRows, ftsRows, nil
}

func repairMechanicQuarantineRetention(ctx context.Context, store *db.Store, now time.Time) (int64, error) {
	return store.PurgeExpiredMechanicQuarantine(ctx, now)
}
