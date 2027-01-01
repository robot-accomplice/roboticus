package configcmd

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"roboticus/internal/appstate"
	"roboticus/internal/configstate"
	"roboticus/internal/core"
)

// Values the settings listing prints in place of a stored value.
const (
	settingValueUnset    = "(unset)"
	settingValueRedacted = "[redacted]"
)

// listSettings prints every declared setting with its state. A secret is never read: its row shows
// only whether it is set, so the listing cannot leak a credential.
func (e *appSettingEnv) listSettings(ctx context.Context, out io.Writer) error {
	statuses, err := configstate.AppSettingStatuses(ctx, e.store, e.decls)
	if err != nil {
		return err
	}
	if len(statuses) == 0 {
		_, err := fmt.Fprintln(out, "This app declares no settings.")
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "KEY\tTYPE\tFEATURE\tSET\tVALUE"); err != nil {
		return err
	}
	for _, st := range statuses {
		value, err := e.displayValue(ctx, st)
		if err != nil {
			return err
		}
		d := st.Decl
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%s\n", d.Key, d.Type, d.Feature, st.Set, value); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// displayValue is the VALUE column for one setting.
func (e *appSettingEnv) displayValue(ctx context.Context, st configstate.AppSettingStatus) (string, error) {
	switch {
	case !st.Set:
		return settingValueUnset, nil
	case st.Decl.Type == configstate.SettingTypeSecret:
		return settingValueRedacted, nil
	}
	value, _, err := configstate.AppSettingValue(ctx, e.store, e.ks, st.Decl)
	if err != nil {
		return "", fmt.Errorf("read setting %q: %w", st.Decl.Key, err)
	}
	return value, nil
}

// findInstalledApp returns the registry entry for name, or an error that names the installed apps.
func findInstalledApp(apps []appstate.InstalledApp, name string) (appstate.InstalledApp, error) {
	names := make([]string, 0, len(apps))
	for _, app := range apps {
		if app.Name == name {
			return app, nil
		}
		names = append(names, app.Name)
	}
	if len(names) == 0 {
		return appstate.InstalledApp{}, fmt.Errorf("app %q is not installed: no apps are installed", name)
	}
	return appstate.InstalledApp{}, fmt.Errorf("app %q is not installed: installed apps are %s", name, strings.Join(names, ", "))
}

var appsSettingsCmd = &cobra.Command{
	Use:   "settings <app-id>",
	Short: "List the declared settings of an installed app and their state",
	Long: `Lists every setting that the installed app's manifest declares, with its type, feature, and
whether it is set. Unset settings show (unset). Secret values are never printed.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		apps, err := appstate.ReadRegistry(core.ProfilesRoot())
		if err != nil {
			return fmt.Errorf("read app registry: %w", err)
		}
		app, err := findInstalledApp(apps, args[0])
		if err != nil {
			return err
		}
		cfg, err := core.LoadConfigFromFile(filepath.Join(app.ProfileDir, "roboticus.toml"))
		if err != nil {
			return fmt.Errorf("load config for app %q: %w", app.Name, err)
		}
		env, closeEnv, err := openAppSettingEnvFor(&cfg)
		if err != nil {
			return err
		}
		defer closeEnv()
		return env.listSettings(cmd.Context(), cmd.OutOrStdout())
	},
}
