package admin

import (
	"bufio"
	"context"
	_ "embed"
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

//go:embed mechanic_banner.txt
var mechanicBannerArt string

var MemoryTypes = []string{"sessions", "turns", "episodic_memory", "semantic_memory"}

const (
	mechanicQuarantineRetentionAction = "mechanic_quarantine_retention"

	mechanicActionNameWidth = 30
	// mechanicStatusColWidth is the fixed width of the status column so the detail
	// column aligns across rows regardless of status length ("healthy" is 7,
	// "needs_manual_action" is 19).
	mechanicStatusColWidth = 19
	// mechanicDefaultOutputWidth is the fallback wrap width for long detail when
	// COLUMNS is unset (readable line length; long proposals wrap, never overflow).
	mechanicDefaultOutputWidth = 100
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
		// --fix is an accepted synonym for --repair; either flag enables repair.
		repair, _ := cmd.Flags().GetBool("repair")
		if fix, _ := cmd.Flags().GetBool("fix"); fix {
			repair = true
		}
		return runMechanic(repair)
	},
}

// runMechanic runs the install diagnostics, performing repair side effects when
// repair is true. The bare `fix`/`repair` subcommands call it with repair=true,
// and the root command derives repair from its --repair/--fix flags.
func runMechanic(repair bool) error {
	{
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
			mechanicCheckDatabasePath: dbPath,
			"repair":                  repair,
		}
		if !jsonOut {
			// printMechanicBanner already prints the version under the ASCII art; a
			// second "Version X" line here was redundant.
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
				printMechanicAction(mechanicRepairAction{Name: mechanicCheckDatabasePath, Status: "healthy", Detail: dbPath})
				printMechanicAction(mechanicRepairAction{Name: "disk_usage", Status: "healthy", Detail: fmt.Sprintf("%.2f MB", report["disk_usage_mb"])})
			}
		} else {
			report["status"] = "database_not_found"
			if jsonOut {
				cmdutil.PrintJSON(report)
			} else {
				printMechanicSection("Database summary")
				printMechanicAction(mechanicRepairAction{Name: mechanicCheckDatabasePath, Status: "failed", Detail: dbPath + " not found"})
			}
			return nil
		}
		store, err := db.Open(dbPath)
		if err != nil {
			return fmt.Errorf("failed to open database: %w", err)
		}
		defer func() { _ = store.Close() }()

		ctx := context.Background()

		runMechanicDiagnostics(ctx, store, report, jsonOut)

		runMechanicHardwareAssessment(ctx, cfg, report, jsonOut)

		if repair {
			if err := runMechanicRepairPhase(ctx, store, cfg, report, jsonOut); err != nil {
				if jsonOut {
					cmdutil.PrintJSON(report)
				}
				return err
			}
			// Fold in the propose-only maintenance domains (config, workspace,
			// plugins-skills, security, autonomic, model-fit, tool-bloat): propose,
			// show, and apply on one explicit confirmation. Interactive only — under
			// --json there is no operator to confirm the reversible writes.
			if !jsonOut {
				if err := repairMechanicDomains(ctx, buildMechanicDeps(store, &cfg), promptMechanicItem); err != nil {
					printMechanicAction(mechanicRepairAction{Name: mechanicDomainMaintenance, Status: "failed", Detail: err.Error()})
				}
			}
		}

		if jsonOut {
			cmdutil.PrintJSON(report)
		}
		return nil
	}
}

// newMechanicRepairCmd builds a bare subcommand (for example `mechanic fix` or
// `mechanic repair`) that runs the same repair path as `mechanic --repair`.
func newMechanicRepairCmd(use string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: "Apply repairs: install, database, and all maintenance domains (with confirmation)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMechanic(true)
		},
	}
}

func init() {
	mechanicCmd.Flags().Bool("repair", false, "run VACUUM and integrity check")
	// mechanic is TWO subcommands: `check` (read-only diagnostics across all
	// maintenance domains) and `repair` (apply, with confirmation). The former
	// per-domain subcommands (config-repair, autonomic, workspace, plugins-skills,
	// security) and the `fix` alias are folded into these two.
	mechanicCmd.AddCommand(newCheckCmd(false))
	mechanicCmd.AddCommand(newMechanicRepairCmd("repair"))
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
			add(name, mechanicStatusNeedsManualAction, "path is empty in effective configuration")
			continue
		}
		info, err := os.Stat(dir)
		switch {
		case err == nil && info.IsDir():
			add(name, "healthy", dir+" exists")
		case err == nil && !info.IsDir():
			add(name, mechanicStatusNeedsManualAction, dir+" exists but is not a directory")
		case os.IsNotExist(err):
			if !repair {
				add(name, mechanicStatusNeedsManualAction, dir+" is missing")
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
		add(mechanicCheckConfigFile, "healthy", configPath+" exists")
	} else if os.IsNotExist(err) {
		if !repair {
			add(mechanicCheckConfigFile, mechanicStatusNeedsManualAction, configPath+" is missing")
		} else if writeErr := writeDefaultMechanicConfig(configPath); writeErr != nil {
			add(mechanicCheckConfigFile, "failed", writeErr.Error())
		} else {
			add(mechanicCheckConfigFile, "repaired", "created "+configPath)
		}
	} else {
		add(mechanicCheckConfigFile, "failed", fmt.Sprintf("stat %s: %v", configPath, err))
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
		return []mechanicRepairAction{{Name: mechanicCheckSensitiveFilePermissions, Status: "skipped", Detail: "not applicable on Windows"}}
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
				Name:   mechanicCheckSensitiveFilePermissions,
				Status: mechanicStatusNeedsManualAction,
				Detail: clean + " has permissions wider than 0600",
			}}
		}
		if err := os.Chmod(clean, 0o600); err != nil {
			return []mechanicRepairAction{{
				Name:   mechanicCheckSensitiveFilePermissions,
				Status: "failed",
				Detail: fmt.Sprintf("chmod 0600 %s: %v", clean, err),
			}}
		}
		repaired++
	}
	switch {
	case repaired > 0:
		return []mechanicRepairAction{{
			Name:   mechanicCheckSensitiveFilePermissions,
			Status: "repaired",
			Detail: fmt.Sprintf("tightened %d sensitive file permission set(s)", repaired),
		}}
	case checked > 0:
		return []mechanicRepairAction{{
			Name:   mechanicCheckSensitiveFilePermissions,
			Status: "healthy",
			Detail: fmt.Sprintf("checked %d sensitive file(s); permissions already tight", checked),
		}}
	default:
		return []mechanicRepairAction{{
			Name:   mechanicCheckSensitiveFilePermissions,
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
			Status:           mechanicStatusNeedsManualAction,
			Detail:           "Go toolchain is required for Go-backed skill/plugin helpers",
			SuggestedCommand: platformGoInstallCommand(),
		})
		return append(actions, mechanicRepairAction{
			Name:             mechanicCheckGoshScriptingEngine,
			Status:           mechanicStatusNeedsManualAction,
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
			Name:   mechanicCheckGoshScriptingEngine,
			Status: "healthy",
			Detail: "found " + goshPath,
		})
		return actions
	}

	command := goPath + " install github.com/drewwalton19216801/gosh@latest"
	if !prompt || !confirmMechanicAction("Install missing gosh scripting engine?", command) {
		actions = append(actions, mechanicRepairAction{
			Name:             mechanicCheckGoshScriptingEngine,
			Status:           mechanicStatusNeedsManualAction,
			Detail:           "gosh is missing; it is used by Go-backed script/plugin workflows",
			SuggestedCommand: command,
		})
		return actions
	}
	output, err := run(ctx, goPath, "install", "github.com/drewwalton19216801/gosh@latest")
	if err != nil {
		actions = append(actions, mechanicRepairAction{
			Name:             mechanicCheckGoshScriptingEngine,
			Status:           "failed",
			Detail:           fmt.Sprintf("install failed: %v: %s", err, strings.TrimSpace(string(output))),
			SuggestedCommand: command,
		})
		return actions
	}
	if goshPath, err := lookPath("gosh"); err == nil {
		actions = append(actions, mechanicRepairAction{
			Name:   mechanicCheckGoshScriptingEngine,
			Status: "repaired",
			Detail: "installed " + goshPath,
		})
		return actions
	}
	// go install succeeded; the binary lands in GOBIN (or GOPATH/bin) even when that
	// directory is not on the user's PATH. Resolve it by ABSOLUTE path and report
	// repaired rather than punting "add it to PATH" -- the toolchain helpers can invoke
	// gosh by path. This closes the self-completing-repair gap (no manual punt after a
	// successful install).
	if goshPath := goshBinaryPath(ctx, goPath, run); goshPath != "" {
		actions = append(actions, mechanicRepairAction{
			Name:   mechanicCheckGoshScriptingEngine,
			Status: "repaired",
			Detail: "installed " + goshPath + " (resolved by absolute path; $(go env GOPATH)/bin is not on PATH)",
		})
		return actions
	}
	actions = append(actions, mechanicRepairAction{
		Name:             mechanicCheckGoshScriptingEngine,
		Status:           mechanicStatusNeedsManualAction,
		Detail:           "gosh install completed but its location could not be resolved from `go env`",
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

// goshBinaryPath returns the absolute path where `go install` places the gosh binary
// (GOBIN if set, else GOPATH/bin), so a freshly-installed gosh can be resolved by path
// even when that directory is not on the user's PATH. Returns "" when the Go env can't
// be read.
func goshBinaryPath(ctx context.Context, goPath string, run func(context.Context, string, ...string) ([]byte, error)) string {
	name := "gosh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if out, err := run(ctx, goPath, "env", "GOBIN"); err == nil {
		if gobin := strings.TrimSpace(string(out)); gobin != "" {
			return filepath.Join(gobin, name)
		}
	}
	if out, err := run(ctx, goPath, "env", "GOPATH"); err == nil {
		if gopath := strings.TrimSpace(string(out)); gopath != "" {
			return filepath.Join(gopath, "bin", name)
		}
	}
	return ""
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

// promptMechanicItem is the interactive item prompter for the granular maintenance
// walk: it asks whether to apply one proposed unit, offering yes / no / all / none
// where all and none are scoped to the current domain (all = accept every
// remaining unit in this domain; none = decline them). An empty or unrecognized
// answer declines just this unit (safe default); EOF/read error declines the rest
// of the domain, so ambiguous input never applies a reversible-but-unwanted change.
func promptMechanicItem(domain string, index, total int) mechanicDecision {
	fmt.Printf("  apply %s proposal %d/%d? [y]es/[n]o/[a]ll/[none]: ", domain, index, total)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return decideNoneInDomain
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return decideYes
	case "a", "all":
		return decideAllInDomain
	case "none":
		return decideNoneInDomain
	default: // "n", "no", empty, or unrecognized: decline this unit, keep going
		return decideNo
	}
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
