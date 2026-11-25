package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"kopos/cmd/admin"
	"kopos/cmd/agent"
	"kopos/cmd/channels"
	"kopos/cmd/configcmd"
	"kopos/cmd/internal/cmdutil"
	"kopos/cmd/media"
	"kopos/cmd/models"
	"kopos/cmd/operatorcmd"
	"kopos/cmd/packcmd"
	"kopos/cmd/schedule"
	"kopos/cmd/servecmd"
	"kopos/cmd/skills"
	"kopos/cmd/traces"
	"kopos/cmd/tuicmd"
	"kopos/cmd/updatecmd"
	"kopos/cmd/usercmd"
	"kopos/cmd/wallet"
	"kopos/internal/core"
	"kopos/internal/security"
)

var cfgFile string

// rootCmd is the base command for kopos.
var rootCmd = &cobra.Command{
	Use:   "kopos",
	Short: "Kopos: autonomous agent runtime",
	Long:  `Kopos is an autonomous agent runtime with multi-channel chat, LLM orchestration, memory, and tool execution.`,
}

const (
	cliGroupRuntime      = "runtime"
	cliGroupConfig       = "config"
	cliGroupIntelligence = "intelligence"
	cliGroupAutomation   = "automation"
	cliGroupAdmin        = "admin"
	cliGroupHelp         = "help"
)

var rootCommandGroupsAdded bool

// Execute adds all child commands to the root command and sets flags.
func Execute() {
	// Landlock re-exec shim entry point. When this process was launched as a
	// confined child (argv[1] == the sandbox sentinel), this applies the
	// inherited Landlock policy to the current process and execs the real
	// target — it never returns on that path. For a normal CLI invocation, and
	// on every non-Linux platform, it is a no-op. It MUST run before cobra
	// parses/dispatches so a confined child peels off into its target instead of
	// re-running kopos. See internal/security.HandleLandlockReexec.
	security.HandleLandlockReexec()

	configureRootCommandGroups()
	// ExecuteC returns the command that actually ran/failed so the error can be
	// rendered in the CLI design language (see renderCommandError). cobra's own
	// error + usage printing is silenced in init() so it does not also print them.
	cmd, err := rootCmd.ExecuteC()
	if err != nil {
		renderCommandError(cmd, err)
		os.Exit(1)
	}
}

// renderCommandError prints a failed command's error in the CLI design language:
// the error line STANDS ALONE — a blank line before and after, in the error (red)
// color — so it never butts against the command's own output or the usage block.
// This is the single systemic enforcement point: cobra's default error/usage
// printing is silenced on rootCmd, so every command error renders this way. Usage
// still follows (cobra's on-error behavior, preserved), now cleanly separated from
// the error by the trailing blank line. Errors go to stderr, like cobra's default.
func renderCommandError(cmd *cobra.Command, err error) {
	out := cmd.ErrOrStderr()
	theme := cmdutil.CLITheme()
	_, _ = fmt.Fprintf(out, "\n%s\n\n", theme.CLIError("Error: "+err.Error()))
	_, _ = fmt.Fprint(out, cmd.UsageString())
}

func init() {
	cobra.OnInitialize(initConfig, initLogger)

	rootCmd.PersistentFlags().StringVarP(&cfgFile, "config", "c", "", "config file (default ~/.kopos/kopos.toml)")
	rootCmd.PersistentFlags().Int("port", core.DefaultServerPort, "server port")
	rootCmd.PersistentFlags().String("bind", core.DefaultServerBind, "server bind address")
	rootCmd.PersistentFlags().String("url", "", "gateway URL for management commands (env: KOPOS_URL)")
	rootCmd.PersistentFlags().String("api-key", "", "server.api_key to present to a running daemon (env: KOPOS_API_KEY)")
	rootCmd.PersistentFlags().String("profile", "", "profile name for state isolation (env: KOPOS_PROFILE)")
	rootCmd.PersistentFlags().String("color", "auto", "color output: auto, always, never")
	rootCmd.PersistentFlags().String("theme", "crt-green", "color theme (env: KOPOS_THEME)")
	rootCmd.PersistentFlags().Bool("no-draw", false, "disable CRT typewriter draw effect")
	rootCmd.PersistentFlags().Bool("nerdmode", false, "retro mode (env: KOPOS_NERDMODE)")
	rootCmd.PersistentFlags().Bool("quiet", false, "suppress informational output")
	rootCmd.PersistentFlags().Bool("json", false, "output structured JSON")

	_ = viper.BindPFlag("server.port", rootCmd.PersistentFlags().Lookup("port"))
	_ = viper.BindPFlag("server.bind", rootCmd.PersistentFlags().Lookup("bind"))
	_ = viper.BindPFlag("gateway.url", rootCmd.PersistentFlags().Lookup("url"))
	_ = viper.BindPFlag("config", rootCmd.PersistentFlags().Lookup("config"))
	_ = viper.BindPFlag("server.api_key", rootCmd.PersistentFlags().Lookup("api-key"))
	_ = viper.BindPFlag("profile", rootCmd.PersistentFlags().Lookup("profile"))
	_ = viper.BindPFlag("color", rootCmd.PersistentFlags().Lookup("color"))
	_ = viper.BindPFlag("quiet", rootCmd.PersistentFlags().Lookup("quiet"))
	_ = viper.BindPFlag("json", rootCmd.PersistentFlags().Lookup("json"))
	_ = viper.BindEnv("config", "KOPOS_CONFIG")
	_ = viper.BindEnv("server.api_key", "KOPOS_API_KEY")

	// CLI design language: always leave exactly one trailing newline before
	// returning to the shell prompt, so command output never butts directly
	// against the prompt. This is the single systemic enforcement point — every
	// command inherits it. cobra skips PersistentPostRun when RunE errors, which
	// is correct: error text goes to stderr and shouldn't get a trailing blank.
	rootCmd.PersistentPostRun = func(cmd *cobra.Command, args []string) {
		_, _ = fmt.Fprintln(os.Stdout)
	}

	// CLI design language: replace cobra's default error rendering (a plain
	// "Error:" line butted directly against prior output, then usage) with the
	// single systemic renderer in renderCommandError (red, blank line before and
	// after). Silence cobra's built-in error + usage printing so it does not also
	// print them; the renderer reproduces usage-on-error after the error block.
	rootCmd.SilenceErrors = true
	rootCmd.SilenceUsage = true

	// Register commands from domain subpackages.
	registerSubpackageCommands()
	configureRootCommandGroups()
}

// registerSubpackageCommands adds all commands from domain subpackages to rootCmd.
func registerSubpackageCommands() {
	rootCmd.AddCommand(agent.Commands()...)
	rootCmd.AddCommand(models.Commands()...)
	rootCmd.AddCommand(channels.Commands()...)
	rootCmd.AddCommand(configcmd.Commands()...)
	rootCmd.AddCommand(media.Commands()...)
	rootCmd.AddCommand(schedule.Commands()...)
	rootCmd.AddCommand(wallet.Commands()...)
	rootCmd.AddCommand(operatorcmd.Commands()...)
	rootCmd.AddCommand(packcmd.Commands()...)
	rootCmd.AddCommand(usercmd.Commands()...)
	rootCmd.AddCommand(admin.Commands()...)
	rootCmd.AddCommand(skills.Commands()...)
	rootCmd.AddCommand(traces.Commands()...)
	rootCmd.AddCommand(tuicmd.Commands()...)
	rootCmd.AddCommand(updatecmd.Commands()...)
	rootCmd.AddCommand(servecmd.Commands()...)
}

func configureRootCommandGroups() {
	if !rootCommandGroupsAdded {
		rootCmd.AddGroup(
			&cobra.Group{ID: cliGroupRuntime, Title: "Runtime & Operations"},
			&cobra.Group{ID: cliGroupConfig, Title: "Configuration, Identity & Security"},
			&cobra.Group{ID: cliGroupIntelligence, Title: "Agent Intelligence & Resources"},
			&cobra.Group{ID: cliGroupAutomation, Title: "Automation & Channels"},
			&cobra.Group{ID: cliGroupAdmin, Title: "Administration"},
			&cobra.Group{ID: cliGroupHelp, Title: "Help"},
		)
		rootCmd.SetHelpCommandGroupID(cliGroupHelp)
		rootCmd.SetCompletionCommandGroupID(cliGroupHelp)
		rootCommandGroupsAdded = true
	}

	commandGroups := map[string]string{
		"serve":      cliGroupRuntime,
		"status":     cliGroupRuntime,
		"mechanic":   cliGroupRuntime,
		"logs":       cliGroupRuntime,
		"daemon":     cliGroupRuntime,
		"service":    cliGroupRuntime,
		"web":        cliGroupRuntime,
		"tui":        cliGroupRuntime,
		"init":       cliGroupConfig,
		"setup":      cliGroupConfig,
		"config":     cliGroupConfig,
		"profile":    cliGroupConfig,
		"apps":       cliGroupConfig,
		"auth":       cliGroupConfig,
		"keystore":   cliGroupConfig,
		"provider":   cliGroupConfig,
		"security":   cliGroupConfig,
		"operator":   cliGroupConfig,
		"user":       cliGroupConfig,
		"wallet":     cliGroupConfig,
		"models":     cliGroupIntelligence,
		"circuit":    cliGroupIntelligence,
		"agents":     cliGroupIntelligence,
		"agency":     cliGroupIntelligence,
		"sessions":   cliGroupIntelligence,
		"traces":     cliGroupIntelligence,
		"memory":     cliGroupIntelligence,
		"skills":     cliGroupIntelligence,
		"plugins":    cliGroupIntelligence,
		"mcp":        cliGroupIntelligence,
		"ingest":     cliGroupIntelligence,
		"pack":       cliGroupIntelligence,
		"schedule":   cliGroupAutomation,
		"cron":       cliGroupAutomation,
		"channels":   cliGroupAutomation,
		"voice":      cliGroupAutomation,
		"camera":     cliGroupAutomation,
		"video":      cliGroupAutomation,
		"admin":      cliGroupAdmin,
		"metrics":    cliGroupRuntime,
		"update":     cliGroupRuntime,
		"upgrade":    cliGroupRuntime,
		"version":    cliGroupRuntime,
		"migrate":    cliGroupRuntime,
		"reset":      cliGroupRuntime,
		"uninstall":  cliGroupRuntime,
		"completion": cliGroupHelp,
	}
	for _, command := range rootCmd.Commands() {
		if groupID, ok := commandGroups[command.Name()]; ok {
			command.GroupID = groupID
		}
	}
}

func initConfig() {
	// Track which config search path the operator actually got so we can
	// log it explicitly. The pre-v1.0.6 behavior silently swallowed
	// ConfigFileNotFoundError and fell through to DefaultConfig, which
	// produced the rogue ambient `~/.kopos/kopos.db` whenever
	// viper couldn't find kopos.toml (sudo invocations that reset
	// HOME, scripts that don't propagate env, etc.). Operators had no
	// way to spot this from the CLI output — the daemon just silently
	// opened the wrong DB.
	var searchSource string
	// Clear any instance root recorded by an earlier initConfig in this process, so a
	// second call cannot inherit a stale value. Only the --profile branch records one.
	core.SetInstanceConfigDir("")
	switch {
	case cfgFile != "":
		viper.SetConfigFile(cfgFile)
		searchSource = "--config flag: " + cfgFile
	case os.Getenv("KOPOS_CONFIG") != "":
		envCfg := os.Getenv("KOPOS_CONFIG")
		viper.SetConfigFile(envCfg)
		searchSource = "KOPOS_CONFIG env: " + envCfg
	case profileName() != "":
		// A profile (installed via `apps install`) lives at its own isolated
		// config under <configDir>/profiles/<name>/kopos.toml. An explicit
		// --config / KOPOS_CONFIG above always wins over --profile.
		name := profileName()
		// Record the INSTANCE root before the profile's own config becomes the loaded
		// config. ConfigDir() is still the instance root here, because
		// SetConfigFilePathOverride runs only after viper.ReadInConfig below. This is
		// the only point in the process that knows both the instance root and the
		// profile name, so core.ProfilesRoot() can stay correct for every later caller.
		core.SetInstanceConfigDir(core.ConfigDir())
		profileCfg := filepath.Join(core.ProfilesRoot(), name, "kopos.toml")
		viper.SetConfigFile(profileCfg)
		searchSource = "--profile " + name + ": " + profileCfg
	default:
		configDir := core.ConfigDir()
		viper.AddConfigPath(configDir)
		viper.SetConfigName("kopos")
		viper.SetConfigType("toml")
		searchSource = "search path: " + filepath.Join(configDir, "kopos.toml")
	}

	// Seed viper with the built-in defaults BEFORE reading any file, so a run with no config file
	// is usable rather than empty.
	//
	// The fallback path below warns that missing config means "falling back to built-in defaults",
	// and TestInitConfig_NoFile asserts they exist -- but nothing ever set them. The test passed
	// only on machines that HAD a config file: initConfig searches the real config directory, found
	// the developer's own config, and read its values. On a clean HOME it failed at HEAD exactly as
	// it does now, so the daemon really would boot with no database path and no log directory. The
	// product rename surfaced it by changing which path is searched; it did not cause it.
	//
	// Seeded from the same DefaultConfig the rest of the system uses, so there is one source of
	// defaults rather than a hand-listed copy here that drifts from it.
	seedViperDefaults(core.DefaultConfig())

	viper.SetEnvPrefix("KOPOS")
	viper.AutomaticEnv()

	if err := viper.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); ok {
			// Loud warning: the operator ran a CLI verb that needs
			// config, but no config file was found. Falling back to
			// built-in defaults will cause the daemon to open
			// ~/.kopos/kopos.db rather than the configured
			// state.db, plant ambient empty stubs in workspace/, and
			// generally look like the wrong kopos is running.
			// Surfacing this loudly is the only way the operator can
			// catch the silent-default failure mode that produced the
			// v1.0.5 rogue-DB report.
			fmt.Fprintf(os.Stderr,
				"warning: no kopos config file found (%s); using built-in defaults, this is likely not what you want.\n"+
					"  Run `kopos init` to create one, or pass --config / set KOPOS_CONFIG to point at an existing file.\n",
				searchSource)
			// Also record on the system-warnings surface so the
			// dashboard banner and bootStepWarn paths can pick it
			// up — log lines are easy to miss; the dashboard banner
			// keeps showing it until the operator addresses the
			// underlying condition.
			core.AddSystemWarning(core.SystemWarning{
				Code:     core.WarningCodeConfigDefaultsUsed,
				Title:    "No config file loaded, running on built-in defaults",
				Detail:   "Searched: " + searchSource + ". Without a config file, the daemon will open the default database (~/.kopos/kopos.db) and run with the default agent identity, which is almost certainly not the runtime you intended.",
				Remedy:   "Run `kopos init` to create a config, or pass --config / set KOPOS_CONFIG to point at an existing file.",
				Severity: core.SystemWarningSeverityHigh,
			})
		} else {
			fmt.Fprintf(os.Stderr, "warning: config file error (%s): %v\n", searchSource, err)
		}
		return
	}
	// Record the resolved config file so every config WRITE (ApplyConfigPatch and all
	// callers built on core.ConfigFilePath) targets the running instance's config —
	// not the hardcoded ~/.kopos default. Without this, a daemon started with
	// --config / KOPOS_CONFIG / --profile loads the right config but writes patches
	// (catalog install, enable/disable, settings save) to ~/.kopos, leaking across
	// instances (a dev daemon could mutate the production config).
	if used := viper.ConfigFileUsed(); used != "" {
		core.SetConfigFilePathOverride(used)
	}
	// Successfully loaded. Commands that need to surface config provenance
	// should do so inside their own output contract rather than emitting a
	// global line before the command renderer starts.
}

// profileName returns the selected profile name from the --profile flag or the
// KOPOS_PROFILE env var (empty if neither is set).
func profileName() string {
	if p := strings.TrimSpace(viper.GetString("profile")); p != "" {
		return p
	}
	return strings.TrimSpace(os.Getenv("KOPOS_PROFILE"))
}

// loadConfig unmarshals viper config into a core.Config struct.
// Deprecated: use cmdutil.LoadConfig() in subpackages.
func loadConfig() (core.Config, error) {
	return cmdutil.LoadConfig()
}

func initLogger() {
	format := resolveLogFormat()
	// Operational logs must NOT land on a terminal the process owns: the
	// long-running `serve` daemon AND the interactive `tui` both emit (or
	// inherit) ERR/WARN/INFO lines that corrupt progress spinners and the
	// full-screen terminal UI (an LLM-provider-failure ERR row stomped a soak
	// progress line; the TUI rendered raw log rows into its viewport). Route
	// them to a file in Server.LogDir instead; the `kopos logs` command
	// reads that same directory back. One-shot CLI commands keep stderr — their
	// intentional output goes through cmdutil/print helpers, not this logger,
	// and they run quiet (level=error) anyway.
	if shouldRouteLogsToFile() {
		logFile := core.ResolveDaemonLogFilePath(viper.GetString("server.log_dir"))
		maxDays := viper.GetInt("server.log_max_days")
		if maxDays <= 0 {
			maxDays = core.DefaultConfig().Server.LogMaxDays
		}
		if err := core.ConfigureFileLogger(logFile, format, maxDays); err != nil {
			// Fail loud, don't lose logs: ConfigureFileLogger already fell
			// back to stderr. Tell the operator once, on stderr, why.
			fmt.Fprintf(os.Stderr, "warning: could not open log file (%v); logging to stderr instead\n", err)
		}
	} else {
		core.ConfigureLogger(nil, format)
	}

	// Log level priority: KOPOS_LOG_LEVEL env var (any command) > the rule
	// below. Structured logs are NOT the CLI's output channel — interactive
	// commands render their own themed output — so only the terminal-owning
	// processes (`serve`, `tui`) log at the configured level, and only because
	// their logs now go to a FILE (never the terminal). Every one-shot command
	// runs quiet, so daemon internals (migrations, store warnings, shutdown
	// noise) don't vomit raw JSON log lines into command output.
	level := os.Getenv("KOPOS_LOG_LEVEL")
	if level == "" {
		if ownsTerminal() {
			level = viper.GetString("agent.log_level")
			if level == "" {
				level = "info"
			}
		} else {
			level = "error"
		}
	}
	core.SetLogLevel(level)
}

// resolveLogFormat selects the log encoding: KOPOS_LOG_FORMAT env var >
// agent.log_format config > console default. A service-installed daemon can set
// json so its logs are aggregator/jq-friendly; interactive use stays console.
func resolveLogFormat() string {
	if f := os.Getenv("KOPOS_LOG_FORMAT"); f != "" {
		return f
	}
	if f := viper.GetString("agent.log_format"); f != "" {
		return f
	}
	return core.LogFormatConsole
}

// isDaemonInvocation reports whether this process is the long-running daemon
// (`kopos serve`, which is also what the installed service runs) versus an
// interactive CLI command. The daemon logs at the configured level; CLI commands
// run quiet.
func isDaemonInvocation() bool {
	for _, a := range os.Args[1:] {
		if a == "serve" {
			return true
		}
	}
	return false
}

// ownsTerminal reports whether this process owns the terminal for its lifetime
// and therefore must route operational logs to the file sink instead of
// stderr: the long-running daemon (`serve`) and the full-screen interactive
// `tui`. Both would otherwise have ERR/WARN/INFO log lines stomp their UI —
// the TUI inherits the global console logger via cobra.OnInitialize, so without
// this any log line emitted mid-session renders straight into its viewport.
// One-shot CLI commands do not own the terminal: their themed output is the
// whole of their lifetime and they run quiet, so they keep stderr.
func ownsTerminal() bool {
	if isDaemonInvocation() {
		return true
	}
	for _, a := range os.Args[1:] {
		if a == "tui" {
			return true
		}
	}
	return false
}

// shouldRouteLogsToFile reports whether operational logs must be diverted to the
// file sink instead of stderr. That is needed ONLY when this process both owns the
// terminal (serve/tui) AND is actually attached to a live terminal: a log line only
// stomps a UI when there is a live UI to stomp. A daemon whose stderr is a captured
// pipe/file — a service manager, `kopos serve | tee`, or the behavioral-soak
// harness that reads the server's output — is NOT stomping anything, so its logs
// must stay on stderr where the consumer can capture them. Diverting them to a file
// there silently strips operational logs from every captured-serve consumer (it
// broke the soak's sidecar-bind detection, and hides logs from launchd/journald) —
// an observability regression (Rule 14). ownsTerminal() still governs log LEVEL, so
// a non-TTY daemon keeps logging at the configured level, just on stderr.
func shouldRouteLogsToFile() bool {
	return ownsTerminal() && stderrIsTerminal()
}

// stderrIsTerminal reports whether stderr is a live terminal (character device)
// rather than a pipe or regular file. Dependency-free isatty.
func stderrIsTerminal() bool {
	fi, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// ensureParentDir creates the parent directory for a file path.
// Deprecated: use cmdutil.EnsureParentDir() in subpackages.
func ensureParentDir(path string) error {
	return os.MkdirAll(filepath.Dir(path), 0o700)
}

// seedViperDefaults registers the built-in configuration as viper defaults, so every key resolves
// even when no config file exists. Flattening via the struct's own serialisation keeps this honest:
// a new config field is defaulted automatically instead of needing a line added here.
func seedViperDefaults(cfg core.Config) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return
	}
	var walk func(prefix string, node map[string]any)
	walk = func(prefix string, node map[string]any) {
		for k, v := range node {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			if child, ok := v.(map[string]any); ok {
				walk(key, child)
				continue
			}
			viper.SetDefault(key, v)
		}
	}
	walk("", tree)
}
