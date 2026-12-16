package agent

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"kopos/cmd/internal/cmdutil"
	memorycore "kopos/internal/agent/memory"
)

var seedCmd = &cobra.Command{
	Use:   "seed",
	Short: "Validate, lend, list, and withdraw expert knowledge seed packs",
	Long: "Seed packs let a human expert or operator lend typed facts, lessons, procedures, and " +
		"verification questions to an instance with full provenance. Learned facts always win over " +
		"seeded rows, and withdrawing a pack retires only pack-owned rows while keeping the audit record.",
}

var seedCheckCmd = &cobra.Command{
	Use:   "check [pack.yaml]",
	Short: "Validate a seed pack file and show what each entry becomes",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		pack, err := loadSeedPackFile(args[0])
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Seed pack %s v%s (author: %s, trust: %s)\n", pack.ID, pack.Version, pack.Author, pack.Trust)
		if pack.Description != "" {
			fmt.Fprintf(out, "Description: %s\n", pack.Description)
		}
		fmt.Fprintf(out, "Entries: %d facts, %d lessons, %d procedures, %d questions\n\n",
			len(pack.Facts), len(pack.Lessons), len(pack.Procedures), len(pack.Questions))
		for _, f := range pack.Facts {
			fmt.Fprintf(out, "  [fact -> semantic_memory] %s/%s: %s\n", f.Category, f.Key, truncateReviewValue(f.Value))
		}
		for _, l := range pack.Lessons {
			fmt.Fprintf(out, "  [lesson -> lesson_memory] %s: %s -> %s\n", l.Key, truncateReviewValue(l.Situation), truncateReviewValue(l.Lesson))
		}
		for _, p := range pack.Procedures {
			fmt.Fprintf(out, "  [procedure -> procedural_memory] %s\n", p.Name)
		}
		for i, q := range pack.Questions {
			fmt.Fprintf(out, "  [question #%d] %s (expected: %s)\n", i+1, truncateReviewValue(q.Question), truncateReviewValue(q.Expected))
		}
		return nil
	},
}

var seedLendCmd = &cobra.Command{
	Use:   "lend [pack.yaml]",
	Short: "Preview and lend a seed pack to this instance",
	Long: "Shows what each entry will add, update, or skip (locally learned facts always win), " +
		"and writes nothing until confirmed interactively or with --yes.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		pack, err := loadSeedPackFile(args[0])
		if err != nil {
			return err
		}
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		yes, _ := cmd.Flags().GetBool("yes")

		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()

		ctx := commandContext(cmd)
		prev, err := memorycore.PreviewSeedPack(ctx, store, pack)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Preview for seed pack %s v%s (author: %s, trust: %s)\n", prev.PackID, prev.Version, prev.Author, prev.Trust)
		fmt.Fprintf(out, "Plan: +%d add, ~%d update, %d skip (local wins), %d verification questions\n\n",
			prev.Added, prev.Updated, prev.Skipped, prev.Questions)
		for _, it := range prev.Items {
			fmt.Fprintf(out, "  [%s] %s (%s -> %s): %s\n", it.Action, it.Key, it.Kind, it.TargetTable, it.Detail)
		}
		if dryRun {
			fmt.Fprintln(out, "\nDry run: nothing was written.")
			return nil
		}
		if !yes {
			ok, err := confirmSeedPrompt(cmd.InOrStdin(), out, fmt.Sprintf("\nLend %s v%s to this instance? [y/N]: ", pack.ID, pack.Version))
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(out, "Cancelled: nothing was written.")
				return nil
			}
		}
		if _, err := memorycore.LendSeedPack(ctx, store, pack); err != nil {
			return err
		}
		fmt.Fprintf(out, "Lent seed pack %s v%s (+%d added, ~%d updated, %d skipped).\n",
			prev.PackID, prev.Version, prev.Added, prev.Updated, prev.Skipped)
		return nil
	},
}

var seedWithdrawCmd = &cobra.Command{
	Use:   "withdraw [pack-id]",
	Short: "Withdraw a lent seed pack without touching locally learned overrides",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()
		res, err := memorycore.WithdrawSeedPack(commandContext(cmd), store, args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Withdrew seed pack %s (%d pack entries retired, %d locally superseded entries preserved). Audit record kept.\n",
			res.PackID, res.Withdrawn, res.Preserved)
		return nil
	},
}

var seedListCmd = &cobra.Command{
	Use:   "list",
	Short: "List seed packs lent to or withdrawn from this instance",
	RunE: func(cmd *cobra.Command, args []string) error {
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()
		loans, err := memorycore.ListSeedPackLoans(commandContext(cmd), store)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(loans))
		for _, l := range loans {
			rows = append(rows, []string{l.ID, l.Version, l.Status, l.Trust, l.Author, fmt.Sprint(l.ActiveCount)})
		}
		cmdutil.OutputTable([]string{"Pack ID", "Version", "Status", "Trust", "Author", "Active Entries"}, rows)
		return nil
	},
}

func loadSeedPackFile(path string) (*memorycore.SeedPack, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read seed pack %s: %w", path, err)
	}
	return memorycore.ParseSeedPack(data)
}

func confirmSeedPrompt(in io.Reader, out io.Writer, prompt string) (bool, error) {
	fmt.Fprint(out, prompt)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !strings.EqualFold(strings.TrimSpace(line), "y") && !strings.EqualFold(strings.TrimSpace(line), "yes") {
		if err == io.EOF {
			return false, nil
		}
		return false, err
	}
	ans := strings.TrimSpace(strings.ToLower(line))
	return ans == "y" || ans == "yes", nil
}

func init() {
	seedLendCmd.Flags().Bool("dry-run", false, "preview changes and exit without writing")
	seedLendCmd.Flags().BoolP("yes", "y", false, "confirm lending without interactive prompt")
	seedCmd.AddCommand(seedCheckCmd, seedLendCmd, seedWithdrawCmd, seedListCmd)
}
