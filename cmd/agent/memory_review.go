// Code organization: the memory review commands (KOP-311 item 2), split from memory.go.
package agent

import (
	"fmt"

	"roboticus/cmd/internal/cmdutil"
	memorycore "roboticus/internal/agent/memory"

	"github.com/spf13/cobra"
)

// reviewDecidedBy names the surface in the decision record. The CLI runs on the operator's own
// machine against the operator's own database, so it is the operator.
const reviewDecidedBy = "operator_cli"

var memoryReviewCmd = &cobra.Command{
	Use:   "review",
	Short: "List memory candidates held because they came from outside-author text",
	Long: "Mail, calendar, web, Slack and MCP text can carry an instruction. A memory candidate made " +
		"from that text is held here and is not recalled. Approve it into memory or reject it.",
	RunE: func(cmd *cobra.Command, args []string) error {
		all, _ := cmd.Flags().GetBool("all")
		status := memorycore.ReviewPending
		if all {
			status = ""
		}
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()
		list, err := memorycore.NewManager(memorycore.DefaultConfig(), store).ListReviewCandidates(commandContext(cmd), status)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(list))
		for _, c := range list {
			rows = append(rows, []string{c.ID, c.Status, c.Layer, c.Origin, c.UntrustedSource, c.Key, truncateReviewValue(c.Value)})
		}
		cmdutil.OutputTable([]string{"ID", "Status", "Layer", "Origin", "Source", "Key", "Value"}, rows)
		return nil
	},
}

var memoryReviewApproveCmd = &cobra.Command{
	Use:   "approve [id]",
	Short: "Write a held candidate into memory",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()
		if err := memorycore.NewManager(memorycore.DefaultConfig(), store).ApproveReviewCandidate(commandContext(cmd), args[0], reviewDecidedBy); err != nil {
			return err
		}
		fmt.Printf("Approved %s. It is now in memory.\n", args[0])
		return nil
	},
}

var memoryReviewRejectCmd = &cobra.Command{
	Use:   "reject [id]",
	Short: "Keep a held candidate out of memory",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		reason, _ := cmd.Flags().GetString("reason")
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()
		if err := memorycore.NewManager(memorycore.DefaultConfig(), store).RejectReviewCandidate(commandContext(cmd), args[0], reviewDecidedBy, reason); err != nil {
			return err
		}
		fmt.Printf("Rejected %s. It stays out of memory.\n", args[0])
		return nil
	},
}

// reviewValueChars bounds the value shown in the list. approve writes the whole stored value.
const reviewValueChars = 80

func truncateReviewValue(v string) string {
	r := []rune(v)
	if len(r) <= reviewValueChars {
		return v
	}
	return string(r[:reviewValueChars]) + "..."
}

func init() {
	memoryReviewCmd.Flags().Bool("all", false, "list decided candidates too")
	memoryReviewRejectCmd.Flags().String("reason", "", "why the candidate stays out")
	memoryReviewCmd.AddCommand(memoryReviewApproveCmd, memoryReviewRejectCmd)
	memoryCmd.AddCommand(memoryReviewCmd)
}
