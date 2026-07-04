// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
)

var modelsGCCmd = &cobra.Command{
	Use:   "gc",
	Short: "Reclaim disk from orphaned model weights (GGUF files)",
	Long: `List, and with --yes delete, downloaded GGUF model weights in the instance
embedder directory that are NOT in active use — neither the bundled embedder nor
the enabled local chat host model.

By default this is a DRY RUN that only shows what would be reclaimed. The active
embedder and chat host weights are never touched; a removed weight is
re-downloaded automatically if its model is re-enabled.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		orphans, err := llm.OrphanedGGUFs(&cfg)
		if err != nil {
			return err
		}
		if len(orphans) == 0 {
			fmt.Println("No orphaned model weights — nothing to reclaim.")
			return nil
		}

		var total int64
		for _, o := range orphans {
			fmt.Printf("  %s  (%s)\n", o.Name, humanizeBytes(o.SizeBytes))
			total += o.SizeBytes
		}

		if yes, _ := cmd.Flags().GetBool("yes"); !yes {
			fmt.Printf("\n%d orphaned weight(s), %s reclaimable. Re-run with --yes to delete.\n",
				len(orphans), humanizeBytes(total))
			return nil
		}

		var reclaimed int64
		removed := 0
		for _, o := range orphans {
			if err := os.Remove(o.Path); err != nil {
				fmt.Printf("failed to remove %s: %v\n", o.Name, err)
				continue
			}
			reclaimed += o.SizeBytes
			removed++
		}
		fmt.Printf("\nReclaimed %s from %d weight file(s).\n", humanizeBytes(reclaimed), removed)
		return nil
	},
}

// humanizeBytes renders a byte count as a human-readable size for CLI output.
func humanizeBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
