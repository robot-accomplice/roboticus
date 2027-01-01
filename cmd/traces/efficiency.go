// efficiency.go reports where a run's tool budget actually went, from recorded state.
//
// It exists because a release-gating failure was attributed to "the workflow ran out of turns" and
// that attribution was never checked. Pulled from tool_calls, the same runs showed a large share of
// every web session spent re-observing state the agent had just changed, and most large tool output
// being content the session had ALREADY received byte-identical. "Ran out of turns" was where the
// run stopped, not why.
//
// Making it a command rather than an ad-hoc query is the point: an efficiency claim should be
// reproducible by anyone against the same database, and a before/after comparison needs the same
// measurement both times.
package traces

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/textutil"
)

func newEfficiencyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "efficiency",
		Short: "Report where each session's tool budget went (reads vs actions, repeats, redundant bytes)",
		Long: "Reads tool_calls and reports, per session: how many calls were ACTIONS versus " +
			"OBSERVATIONS, how often an observation immediately followed the agent's own action " +
			"(the round trip the framework charges to learn what it just did), how many actions " +
			"were issued more than once with identical arguments, and how much delivered tool " +
			"output was byte-identical to output the session had already received.\n\n" +
			"No-argument reads are excluded from the repeat count: two reads of `{}` are two " +
			"different page states, not a repeat, and counting them inflates the figure severely.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			since, _ := cmd.Flags().GetString("since")
			limit, _ := cmd.Flags().GetInt("limit")
			return runEfficiency(cmd.Context(), strings.TrimSpace(since), limit)
		},
	}
	cmd.Flags().String("since", "", "only count tool calls at or after this datetime (e.g. 2026-07-19)")
	cmd.Flags().Int("limit", 20, "max sessions to report, busiest first")
	return cmd
}

func runEfficiency(ctx context.Context, since string, limit int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return err
	}
	defer closeStore()

	rows, err := store.LoadTurnEfficiency(ctx, since, limit)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		fmt.Println("No recorded tool activity in range.")
		return nil
	}

	fmt.Printf("%-14s %6s %6s %6s %7s %7s %7s %10s %8s\n",
		"session", "calls", "act", "read", "read%", "act>read", "repeat", "servedKB", "redundant")
	var totalCalls, totalRepeat int
	var totalServed, totalRedundant int64
	for _, e := range rows {
		id := e.SessionID
		if len(id) > 12 {
			id = textutil.TruncateBytes(id, 12)
		}
		fmt.Printf("%-14s %6d %6d %6d %6.0f%% %7d %7d %10.0f %7.0f%%\n",
			id, e.Calls, e.Actions, e.Reads, e.ReadPercent(), e.ActThenRead, e.RepeatedActions,
			float64(e.BytesServed)/1024, e.RedundantPercent())
		totalCalls += e.Calls
		totalRepeat += e.RepeatedActions
		totalServed += e.BytesServed
		totalRedundant += e.BytesRedundant
	}
	redundantPct := 0.0
	if totalServed > 0 {
		redundantPct = 100 * float64(totalRedundant) / float64(totalServed)
	}
	fmt.Printf("\n%d sessions | %d calls | %d repeated actions | %.0f KB served, %.0f%% of it already delivered\n",
		len(rows), totalCalls, totalRepeat, float64(totalServed)/1024, redundantPct)
	return nil
}
