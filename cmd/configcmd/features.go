package configcmd

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"roboticus/internal/configstate"
)

// Feature states as the features command prints them.
const (
	featureStateReady   = "ready"
	featureStateBlocked = "blocked"
)

// printFeatures writes one row for each feature the active app declares: ready, or blocked with the
// keys that are still unset. It reads only the store, so it works when the daemon is not running.
func (e *appSettingEnv) printFeatures(ctx context.Context, out io.Writer) error {
	if len(e.decls) == 0 {
		_, err := fmt.Fprintln(out, "The active app declares no settings.")
		return err
	}
	states, err := configstate.FeatureStates(ctx, e.store, e.decls)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "FEATURE\tSTATE\tMISSING"); err != nil {
		return err
	}
	for _, f := range states {
		state, missing := featureStateReady, "-"
		if !f.Ready() {
			state, missing = featureStateBlocked, strings.Join(f.Missing, ", ")
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", f.Feature, state, missing); err != nil {
			return err
		}
	}
	return tw.Flush()
}

var configFeaturesCmd = &cobra.Command{
	Use:   "features",
	Short: "List the features of the installed app and the settings each one still needs",
	Long: `Lists each feature that the installed app's manifest declares. A feature is ready when all of
its required settings have a value. A blocked feature names the keys that are still unset. Set them
with: roboticus config set-app-setting <key> <value>`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		env, closeEnv, err := openAppSettingEnv()
		if err != nil {
			return err
		}
		defer closeEnv()
		return env.printFeatures(cmd.Context(), cmd.OutOrStdout())
	},
}

func init() {
	configCmd.AddCommand(configFeaturesCmd)
}
