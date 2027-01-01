// Package cmdutil provides shared helper functions for CLI subpackages.
package cmdutil

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/internal/core"
	buildversion "roboticus/internal/version"
)

// CLITheme resolves the shared human-facing CLI theme from global flags/env.
func CLITheme() *core.Theme {
	return core.ResolveTheme(
		core.ParseColorMode(viper.GetString("color")),
		core.ParseThemeVariant(viper.GetString("theme")),
	)
}

// PrintJSON pretty-prints data as JSON. Respects --quiet and --json flags.
func PrintJSON(data any) {
	if viper.GetBool("quiet") {
		return
	}
	if viper.GetBool("json") {
		b, _ := json.Marshal(data)
		fmt.Println(string(b))
		return
	}
	b, _ := json.MarshalIndent(data, "", "  ")
	fmt.Println(string(b))
}

// OutputResult is the unified output function that respects --json and --quiet flags.
func OutputResult(data any, humanFn func(any)) {
	if viper.GetBool("quiet") {
		return
	}
	if viper.GetBool("json") {
		b, err := json.Marshal(data)
		if err != nil {
			fmt.Fprintf(os.Stderr, "JSON encode error: %v\n", err)
			return
		}
		fmt.Println(string(b))
		return
	}
	if humanFn != nil {
		humanFn(data)
	} else {
		PrintJSON(data)
	}
}

// OutputTable prints a simple table. Used by commands that list items.
func OutputTable(headers []string, rows [][]string) {
	if viper.GetBool("quiet") {
		return
	}
	if viper.GetBool("json") {
		var items []map[string]string
		for _, row := range rows {
			item := make(map[string]string)
			for i, h := range headers {
				if i < len(row) {
					item[h] = row[i]
				}
			}
			items = append(items, item)
		}
		b, _ := json.Marshal(items)
		fmt.Println(string(b))
		return
	}
	columns := make([]core.CLITableColumn, 0, len(headers))
	for _, header := range headers {
		columns = append(columns, core.CLITableColumn{Header: header})
	}
	_, _ = os.Stdout.WriteString(CLITheme().CLITable("", columns, rows) + "\n")
}

// OutputMessage prints a simple message, respecting --quiet.
func OutputMessage(format string, args ...any) {
	if viper.GetBool("quiet") {
		return
	}
	fmt.Printf(format+"\n", args...)
}

// DangerousConfirmation describes a broad destructive or authority-raising CLI
// confirmation. Narrow resource deletes can rely on explicit command grammar;
// high-blast-radius operations should use this helper instead of local prompts.
type DangerousConfirmation struct {
	Action       string
	Target       string
	Impact       string
	BypassFlag   string
	ConfirmToken string
}

// ConfirmDangerousAction asks the operator to confirm a high-blast-radius
// operation with a typed token. It returns false for an intentional abort.
func ConfirmDangerousAction(in io.Reader, out io.Writer, theme *core.Theme, opts DangerousConfirmation) (bool, error) {
	if in == nil {
		in = os.Stdin
	}
	if out == nil {
		out = os.Stdout
	}
	if theme == nil {
		theme = PlainCLITheme()
	}
	token := strings.TrimSpace(opts.ConfirmToken)
	if token == "" {
		token = "YES"
	}
	labelWidth := 7
	_, _ = fmt.Fprintln(out, theme.CLISectionLine("", "Dangerous operation"))
	if opts.Action != "" {
		_, _ = fmt.Fprintln(out, theme.CLIFieldLine("  ", "Action", opts.Action, labelWidth))
	}
	if opts.Target != "" {
		_, _ = fmt.Fprintln(out, theme.CLIFieldLine("  ", "Target", opts.Target, labelWidth))
	}
	if opts.Impact != "" {
		_, _ = fmt.Fprintln(out, theme.CLIFieldLine("  ", "Impact", theme.CLIWarn(opts.Impact), labelWidth))
	}
	if opts.BypassFlag != "" {
		_, _ = fmt.Fprintln(out, theme.CLIFieldLine("  ", "Bypass", opts.BypassFlag, labelWidth))
	}
	_, _ = fmt.Fprintf(out, "  %s Type %s to continue: ", theme.CLIFieldLabel("Confirm", labelWidth), token)
	scanner := bufio.NewScanner(in)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return false, fmt.Errorf("read confirmation: %w", err)
		}
		return false, nil
	}
	return strings.TrimSpace(scanner.Text()) == token, nil
}

// PlainCLITheme returns an unstyled CLI theme for callers that need deterministic
// formatting before global flags are available.
func PlainCLITheme() *core.Theme {
	return core.PlainTheme()
}

// LoadConfig returns the config the daemon runs on: the resolved config file (or the
// built-in defaults when there is none), the provider merges, and the env and flag
// overrides the CLI root recorded. It uses the same core pipeline as every hot reload,
// so boot and reload cannot produce different configs (KOP-437). That pipeline also runs
// HealAliases: `roboticus config init` writes only the treasury cap aliases, and without the
// heal the daemon enforced $500/$2000 where the operator configured $1/$5.
func LoadConfig() (core.Config, error) {
	cfg, err := core.LoadEffectiveConfigFromFile(loadedConfigPath())
	if err != nil {
		return cfg, fmt.Errorf("failed to parse config: %w", err)
	}
	core.WarnEmptyFilesystemAllowlistFailureOpen(&cfg)
	return cfg, nil
}

// loadedConfigPath returns the config file viper resolved, or "" when that file does not
// exist. viper.ConfigFileUsed reports an explicit --profile/--config path even when
// ReadInConfig failed on it; initConfig has already warned that the run uses the built-in
// defaults, so the load must use them too. A file that exists but does not parse is NOT
// mapped to "": that error must reach the caller.
func loadedConfigPath() string {
	path := viper.ConfigFileUsed()
	if path == "" {
		return ""
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return path
}

// EnsureParentDir creates the parent directory for a file path.
func EnsureParentDir(path string) error {
	return os.MkdirAll(filepath.Dir(path), 0o700)
}

// Version mirrors the canonical runtime version. Release builds should stamp
// roboticus/internal/version.Version; this symbol remains for compatibility
// with older local build scripts and tests.
var Version = buildversion.Version

// EffectiveConfigPath returns the config file path from viper or the default location.
//
// Returns the path AS TYPED by the operator — may be relative (if
// `--config configs/prod.toml` was passed) or absolute. For display,
// error messages, and anywhere "what the user typed" matters, use this.
//
// Callers that need a STABLE, filesystem-portable path across different
// working directories (e.g., embedding into a service installation, a
// launchd plist, or a systemd unit where the service manager's CWD
// isn't the shell's CWD) must use EffectiveConfigPathAbs instead.
func EffectiveConfigPath() string {
	if cf := viper.GetString("config"); cf != "" {
		return cf
	}
	if cf := os.Getenv("ROBOTICUS_CONFIG"); cf != "" {
		return cf
	}
	base := ".roboticus"
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		base = filepath.Join(home, ".roboticus")
	}
	// A profile (installed via `apps install`) lives at its own config under
	// <base>/profiles/<name>/roboticus.toml. Mirrors the --profile resolution in
	// the root initConfig so derived paths (the hot-reload watcher, service-install
	// args) match the config the daemon actually loads.
	if p := profileFlag(); p != "" {
		return filepath.Join(base, "profiles", p, "roboticus.toml")
	}
	return filepath.Join(base, "roboticus.toml")
}

// profileFlag returns the selected profile name from --profile or ROBOTICUS_PROFILE.
func profileFlag() string {
	if p := strings.TrimSpace(viper.GetString("profile")); p != "" {
		return p
	}
	return strings.TrimSpace(os.Getenv("ROBOTICUS_PROFILE"))
}

// EffectiveConfigPathAbs returns the config path absolutized against the
// current working directory. This is the install-time variant that
// MUST be used when the resolved path will outlive the current shell
// process — the canonical example is embedding `--config <path>` into
// a service definition (systemd, launchd, Windows SCM). The service
// manager's working directory when it later invokes roboticus is
// /, /var, or some other system-controlled location — a relative path
// would resolve against that, NOT the operator's install-time CWD.
//
// v1.0.6 P2-H: audit flagged that daemon.Install embedded the raw
// EffectiveConfigPath() into service args, so
// `roboticus daemon install --config configs/prod.toml` would later
// boot the service against whatever `configs/prod.toml` resolved to
// from the service manager's working directory — typically nothing at
// all. Absolutizing at install time freezes the intent.
//
// Filepath.Abs errors (invalid PWD, removed CWD) are surfaced to the
// caller, which should refuse to install a service with an ambiguous
// config reference rather than silently embed a broken path.
func EffectiveConfigPathAbs() (string, error) {
	raw := EffectiveConfigPath()
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve config path %q to absolute: %w", raw, err)
	}
	return abs, nil
}

// Context returns the command's context, never nil.
//
// cobra populates a command's context in Execute/ExecuteContext, so it is always present in
// production. It is NOT present when a RunE is invoked directly, which the cmd fitness tests do --
// and a nil context is not inert: core.RunSerializedConfigWrite selects on ctx.Done(), which panics
// on a nil receiver. So a command whose RunE reaches a ctx-selecting callee must funnel through
// here rather than pass cmd.Context() raw.
//
// This is the one place cmd/* handles that, so the `if ctx == nil` guard is not restated per call
// site (where it is easy to omit, and its absence only shows up as a panic in whichever test
// invokes RunE directly).
func Context(cmd *cobra.Command) context.Context {
	if cmd == nil || cmd.Context() == nil {
		return context.Background()
	}
	return cmd.Context()
}

// StdinIsInteractive reports whether stdin is a live terminal rather than a pipe or file.
//
// Interactive commands must not assume a human is present: `roboticus setup < answers.txt`, a CI
// step, or a provisioning script all reach the same RunE. A prompt in those contexts reads EOF and
// silently takes the default, which is how a "confirm before overwriting" guard turns into no guard
// at all. Callers that would prompt must instead refuse and name the explicit flag.
//
// Dependency-free isatty, matching cmd/root.go's stderrIsTerminal.
func StdinIsInteractive() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
