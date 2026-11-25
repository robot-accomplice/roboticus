package configcmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"sort"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	cmdutil "kopos/cmd/internal/cmdutil"
	"kopos/internal/appstate"
	"kopos/internal/configstate"
	"kopos/internal/core"
	"kopos/internal/db"
)

// Audit source strings for the two CLI entry points.
const (
	sourceCLISetup  = "cli_setup"
	sourceCLIConfig = "cli_config"
)

// appSettingEnv is everything a CLI set needs: the store, the keystore for secrets, the declared
// settings of the active app, and who is acting.
type appSettingEnv struct {
	store *db.Store
	ks    *core.Keystore
	decls []configstate.AppSettingDecl
	actor string
}

// set writes one declared setting through the single central write path.
func (e *appSettingEnv) set(ctx context.Context, key, value, source string) error {
	for _, d := range e.decls {
		if d.Key == key {
			return configstate.SetAppSetting(ctx, e.store, e.ks, d, value, e.actor, source)
		}
	}
	keys := make([]string, 0, len(e.decls))
	for _, d := range e.decls {
		keys = append(keys, d.Key)
	}
	if len(keys) == 0 {
		return fmt.Errorf("unknown setting %q: the active app declares no required settings", key)
	}
	return fmt.Errorf("unknown setting %q: declared settings are %s", key, strings.Join(keys, ", "))
}

// promptUnset asks for each unset required setting. An empty answer skips it. A rejected value is
// reported and skipped so one typo does not abort the rest of setup. It ends by naming every feature
// that stays blocked and the keys it still needs.
func (e *appSettingEnv) promptUnset(ctx context.Context, in *bufio.Scanner, out io.Writer, readSecret func() (string, error)) error {
	statuses, err := configstate.AppSettingStatuses(ctx, e.store, e.decls)
	if err != nil {
		return err
	}
	for _, st := range statuses {
		if st.Set {
			continue
		}
		d := st.Decl
		if _, err := fmt.Fprintf(out, "%s (%s, feature %s): %s\n", d.Key, d.Type, d.Feature, d.Description); err != nil {
			return err
		}
		var value string
		if d.Type == configstate.SettingTypeSecret {
			if _, err := fmt.Fprint(out, "  value (input hidden, empty skips): "); err != nil {
				return err
			}
			if readSecret != nil {
				value, err = readSecret()
				if err != nil {
					return fmt.Errorf("read %s: %w", d.Key, err)
				}
			}
			if _, err := fmt.Fprintln(out); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprint(out, "  value (empty skips): "); err != nil {
				return err
			}
			if in.Scan() {
				value = in.Text()
			}
		}
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if err := e.set(ctx, d.Key, value, sourceCLISetup); err != nil {
			if _, werr := fmt.Fprintf(out, "  not set: %v\n", err); werr != nil {
				return werr
			}
		}
	}
	return e.reportBlocked(ctx, out)
}

// reportBlocked prints each feature that still has unset required settings.
func (e *appSettingEnv) reportBlocked(ctx context.Context, out io.Writer) error {
	states, err := configstate.FeatureStates(ctx, e.store, e.decls)
	if err != nil {
		return err
	}
	var blocked []string
	for _, f := range states {
		if !f.Ready() {
			blocked = append(blocked, fmt.Sprintf("%s (missing: %s)", f.Feature, strings.Join(f.Missing, ", ")))
		}
	}
	sort.Strings(blocked)
	if len(blocked) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(out, "Features still blocked until set: %s\n", strings.Join(blocked, "; ")); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Set one later with: kopos config set-app-setting <key> <value>  (--stdin for secrets)")
	return err
}

// readSettingValue takes the value from exactly one source: the argument, or stdin (for secrets, so
// the value never reaches argv or shell history). One trailing newline is dropped.
func readSettingValue(arg string, fromStdin bool, stdin io.Reader) (string, error) {
	switch {
	case arg != "" && fromStdin:
		return "", errors.New("give the value as an argument or with --stdin, not both")
	case fromStdin:
		data, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
		return strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r"), nil
	case arg == "":
		return "", errors.New("a value is required: pass it as an argument or use --stdin")
	}
	return arg, nil
}

// readHiddenLine reads one line without echo when stdin is a terminal, and plainly when it is a pipe.
func readHiddenLine(scanner *bufio.Scanner) func() (string, error) {
	return func() (string, error) {
		if term.IsTerminal(os.Stdin.Fd()) {
			b, err := term.ReadPassword(os.Stdin.Fd())
			return string(b), err
		}
		if scanner != nil && scanner.Scan() {
			return scanner.Text(), nil
		}
		return "", nil
	}
}

// openAppSettingEnv loads the active profile, its kept app manifest, its store and its keystore.
func openAppSettingEnv() (*appSettingEnv, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	return openAppSettingEnvFor(&cfg)
}

// openAppSettingEnvFor opens the app settings of the profile that cfg describes. It is the one place
// that builds an appSettingEnv, for the active profile and for a named installed app alike.
func openAppSettingEnvFor(cfg *core.Config) (*appSettingEnv, func(), error) {
	decls, err := appstate.LoadInstalledSettings(cfg)
	if err != nil {
		return nil, func() {}, err
	}
	store, closeStore, err := cmdutil.OpenRuntimeStore(cfg)
	if err != nil {
		return nil, func() {}, err
	}
	ks, err := core.OpenKeystoreMachineForConfig(cfg)
	if err != nil {
		closeStore()
		return nil, func() {}, fmt.Errorf("open keystore: %w", err)
	}
	actor := "unknown"
	if u, uerr := user.Current(); uerr == nil && u.Username != "" {
		actor = u.Username
	}
	return &appSettingEnv{store: store, ks: ks, decls: decls, actor: actor}, closeStore, nil
}

func finishSetup(cmd *cobra.Command, scanner *bufio.Scanner) {
	promptAppSettingsAfterSetup(cmd, scanner)
	fmt.Println("Run 'kopos serve' to start.")
}

// promptAppSettingsAfterSetup asks for unset required app settings. It never fails setup: problems
// are warnings, because the config is already written. It is silent when the active profile declares
// no required settings, and only lists blocked features when stdin is not a terminal.
func promptAppSettingsAfterSetup(cmd *cobra.Command, scanner *bufio.Scanner) {
	env, closeEnv, err := openAppSettingEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: app settings not checked: %v\n", err)
		return
	}
	defer closeEnv()
	if len(env.decls) == 0 {
		return
	}
	out := cmd.OutOrStdout()
	var rerr error
	if cmdutil.StdinIsInteractive() {
		if _, rerr = fmt.Fprintln(out, "\nRequired app settings (empty answer skips):"); rerr == nil {
			rerr = env.promptUnset(cmd.Context(), scanner, out, readHiddenLine(scanner))
		}
	} else {
		if _, rerr = fmt.Fprintln(out, "\nThis app has required settings. Setup cannot ask without a terminal."); rerr == nil {
			rerr = env.reportBlocked(cmd.Context(), out)
		}
	}
	if rerr != nil {
		fmt.Fprintf(os.Stderr, "warning: app settings: %v\n", rerr)
	}
}

var configSetAppSettingCmd = &cobra.Command{
	Use:   "set-app-setting <key> [value]",
	Short: "Set a required setting declared by the installed app",
	Long: `Sets one required setting that the installed app's manifest declares.
Pass the value as an argument, or use --stdin (recommended for secrets, so the value stays out of
shell history). Secrets are stored in the keystore, never in the database. Every set is audited.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		fromStdin, _ := cmd.Flags().GetBool("stdin")
		var arg string
		if len(args) == 2 {
			arg = args[1]
		}
		value, err := readSettingValue(arg, fromStdin, cmd.InOrStdin())
		if err != nil {
			return err
		}
		env, closeEnv, err := openAppSettingEnv()
		if err != nil {
			return err
		}
		defer closeEnv()
		if err := env.set(cmd.Context(), args[0], value, sourceCLIConfig); err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Set %s\n", args[0])
		return err
	},
}

func init() {
	configSetAppSettingCmd.Flags().Bool("stdin", false, "read the value from stdin")
	configCmd.AddCommand(configSetAppSettingCmd)
}
