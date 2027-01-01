package configcmd

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
)

// approvalsFlags are the parsed flags of `roboticus config approvals`. set names the value flags the
// operator passed, so a flag left out never resets a value to its zero.
type approvalsFlags struct {
	enable, disable     bool
	gate, block         []string
	timeout             int
	spendThreshold      float64
	requireConfirmation string
	set                 map[string]bool
}

func (f approvalsFlags) changes() bool {
	return f.enable || f.disable || len(f.gate) > 0 || len(f.block) > 0 || len(f.set) > 0
}

// applyApprovalsFlags writes the flags into the [approvals] table of a parsed roboticus.toml. The
// canonical writer validates the result, so a bad level or a negative threshold is refused there.
func applyApprovalsFlags(tree map[string]any, f approvalsFlags) error {
	if f.enable && f.disable {
		return fmt.Errorf("--enable and --disable cannot be used together")
	}
	table, _ := tree["approvals"].(map[string]any)
	if table == nil {
		table = map[string]any{}
		tree["approvals"] = table
	}
	switch {
	case f.enable:
		table["enabled"] = true
	case f.disable:
		table["enabled"] = false
	}
	addTools(table, "gated_tools", f.gate)
	addTools(table, "blocked_tools", f.block)
	if f.set["timeout"] {
		table["timeout_seconds"] = f.timeout
	}
	if f.set["spend-threshold"] {
		table["spend_threshold"] = f.spendThreshold
	}
	if f.set["require-confirmation"] {
		table["require_confirmation"] = f.requireConfirmation
	}
	return nil
}

// addTools appends names to a tool list and skips a name the list already has.
func addTools(table map[string]any, key string, names []string) {
	if len(names) == 0 {
		return
	}
	var list []string
	existing, _ := table[key].([]any)
	for _, v := range existing {
		if s, ok := v.(string); ok {
			list = append(list, s)
		}
	}
	for _, n := range names {
		if !slices.Contains(list, n) {
			list = append(list, n)
		}
	}
	table[key] = list
}

// renderApprovals prints the approval policy. With approvals.enabled = false a gated call runs
// with a warning and no approval, so a policy with gates and approvals off gets a warning.
func renderApprovals(out io.Writer, a core.ApprovalsConfig) error {
	confirmation := a.RequireConfirmation
	if confirmation == "" {
		confirmation = core.ConfirmNever
	}
	spend := "off"
	if a.SpendThreshold > 0 {
		spend = "$" + strconv.FormatFloat(a.SpendThreshold, 'f', -1, 64)
	}
	none := func(s []string) string {
		if len(s) == 0 {
			return "none"
		}
		return strings.Join(s, ", ")
	}
	approvers := "any operator"
	if len(a.Approvers) > 0 {
		approvers = strings.Join(a.Approvers, ", ")
	}
	lines := []string{
		fmt.Sprintf("enabled:              %t", a.Enabled),
		fmt.Sprintf("gated_tools:          %s", none(a.GatedTools)),
		fmt.Sprintf("blocked_tools:        %s", none(a.BlockedTools)),
		fmt.Sprintf("spend_threshold:      %s", spend),
		fmt.Sprintf("require_confirmation: %s", confirmation),
		fmt.Sprintf("timeout_seconds:      %d", a.TimeoutSeconds),
		fmt.Sprintf("rules:                %d", len(a.Rules)),
		fmt.Sprintf("approvers:            %s", approvers),
	}
	if gates := approvalGates(a); !a.Enabled && len(gates) > 0 {
		lines = append(lines, "",
			"WARNING: approvals.enabled is false, so "+strings.Join(gates, ", ")+" only warn and the call runs.",
			"Turn approvals on with: roboticus config approvals --enable")
	}
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

// approvalGates names the settings that would ask for approval if approvals were on.
// blocked_tools is not one: a blocked tool is refused whether approvals are on or off.
func approvalGates(a core.ApprovalsConfig) []string {
	var gates []string
	if len(a.GatedTools) > 0 {
		gates = append(gates, "gated_tools")
	}
	for _, r := range a.Rules {
		if r.Action == core.ApprovalActionAsk {
			gates = append(gates, "ask rules")
			break
		}
	}
	if a.SpendThreshold > 0 {
		gates = append(gates, "spend_threshold")
	}
	if a.RequireConfirmation != "" && a.RequireConfirmation != core.ConfirmNever {
		gates = append(gates, "require_confirmation")
	}
	return gates
}

// promptApprovals is the setup wizard step for the two gates. It returns an [approvals] table, or
// "" when the operator keeps both defaults. A gate turns approvals on: with approvals off it would
// only warn.
func promptApprovals(scanner *bufio.Scanner) (string, error) {
	fmt.Print("Ask before a tool spends more than this many dollars (0 for never) [0]: ")
	var spend float64
	if scanner.Scan() {
		if v := strings.TrimSpace(scanner.Text()); v != "" {
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || n < 0 {
				return "", fmt.Errorf("spend limit %q is not a number of dollars, 0 or more", v)
			}
			spend = n
		}
	}
	fmt.Print("Ask before a tool runs by its risk (never/caution/dangerous/always) [never]: ")
	level := ""
	if scanner.Scan() {
		level = strings.ToLower(strings.TrimSpace(scanner.Text()))
		if !core.ValidConfirmationLevel(level) {
			return "", fmt.Errorf("unknown level %q; choose never, caution, dangerous or always", level)
		}
	}
	if level == core.ConfirmNever {
		level = ""
	}
	if spend == 0 && level == "" {
		return "", nil
	}
	var sb strings.Builder
	sb.WriteString("\n[approvals]\nenabled = true\n")
	if spend > 0 {
		fmt.Fprintf(&sb, "spend_threshold = %s\n", strconv.FormatFloat(spend, 'f', -1, 64))
	}
	if level != "" {
		fmt.Fprintf(&sb, "require_confirmation = %q\n", level)
	}
	return sb.String(), nil
}

var configApprovalsCmd = &cobra.Command{
	Use:   "approvals",
	Short: "Show or set the tool approval policy",
	Long: `With no flags, shows the [approvals] policy in roboticus.toml, and warns when gates are set
but approvals are off. With flags, changes the policy. --gate and --block add to their lists.

The order of checks is: the hardline floor, blocked_tools, [[approvals.rules]], gated_tools,
then spend_threshold and require_confirmation. An "allow" rule lifts the last three.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		fl := cmd.Flags()
		f := approvalsFlags{set: map[string]bool{}}
		var err error
		if f.enable, err = fl.GetBool("enable"); err != nil {
			return err
		}
		if f.disable, err = fl.GetBool("disable"); err != nil {
			return err
		}
		if f.gate, err = fl.GetStringSlice("gate"); err != nil {
			return err
		}
		if f.block, err = fl.GetStringSlice("block"); err != nil {
			return err
		}
		if f.timeout, err = fl.GetInt("timeout"); err != nil {
			return err
		}
		if f.spendThreshold, err = fl.GetFloat64("spend-threshold"); err != nil {
			return err
		}
		if f.requireConfirmation, err = fl.GetString("require-confirmation"); err != nil {
			return err
		}
		for _, name := range []string{"timeout", "spend-threshold", "require-confirmation"} {
			if fl.Changed(name) {
				f.set[name] = true
			}
		}
		if !f.changes() {
			configPath, err := cmdutil.EffectiveConfigPathAbs()
			if err != nil {
				return err
			}
			cfg, err := core.LoadConfigFromFile(configPath)
			if err != nil {
				return err
			}
			return renderApprovals(cmd.OutOrStdout(), cfg.Approvals)
		}

		tree, _, err := readConfigTOML()
		if err != nil {
			return err
		}
		if err := applyApprovalsFlags(tree, f); err != nil {
			return err
		}
		raw, err := toml.Marshal(tree)
		if err != nil {
			return fmt.Errorf("failed to marshal TOML: %w", err)
		}
		if _, err := writeConfigTOML(raw, core.ConfigPatchOptions{}); err != nil {
			return err
		}
		var cfg core.Config
		if err := toml.Unmarshal(raw, &cfg); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Approval policy updated. Restart the daemon to apply it.")
		return renderApprovals(cmd.OutOrStdout(), cfg.Approvals)
	},
}

func init() {
	fl := configApprovalsCmd.Flags()
	fl.Bool("enable", false, "turn approvals on")
	fl.Bool("disable", false, "turn approvals off (gated calls then run with a warning)")
	fl.StringSlice("gate", nil, "add a tool to gated_tools (repeatable)")
	fl.StringSlice("block", nil, "add a tool to blocked_tools (repeatable)")
	fl.Int("timeout", 0, "seconds to wait for an approval")
	fl.Float64("spend-threshold", 0, "ask when a call spends more than this many dollars (0 turns it off)")
	fl.String("require-confirmation", "", "ask by tool risk: never, caution, dangerous or always")
	configCmd.AddCommand(configApprovalsCmd)
}
