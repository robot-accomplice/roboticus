package evalcmd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"roboticus/internal/evalpack"
)

// Commands returns the top-level `eval` command tree (`roboticus eval run`).
func Commands() []*cobra.Command {
	evalCmd := &cobra.Command{
		Use:   "eval",
		Short: "Run offline behavioural scenario evaluation packs",
	}

	var packName string
	var filePath string
	var asJSON bool

	runCmd := &cobra.Command{
		Use:   "run",
		Short: "Execute offline behavioural scenarios against a scripted mock provider",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runEvalPack(cmd, packName, filePath, asJSON)
		},
	}
	runCmd.Flags().StringVar(&packName, "pack", "", "Built-in scenario pack name (default: run all built-in packs)")
	runCmd.Flags().StringVar(&filePath, "file", "", "Path to a custom YAML scenario pack file")
	runCmd.Flags().BoolVar(&asJSON, "json", false, "Emit machine-readable JSON report")

	evalCmd.AddCommand(runCmd)
	return []*cobra.Command{evalCmd}
}

func runEvalPack(cmd *cobra.Command, packName, filePath string, asJSON bool) error {
	var packs []evalpack.Pack
	switch {
	case filePath != "":
		p, err := evalpack.LoadPackFromFile(filePath)
		if err != nil {
			return err
		}
		packs = []evalpack.Pack{*p}
	case packName != "":
		p, err := evalpack.LoadPackByName(packName)
		if err != nil {
			return err
		}
		packs = []evalpack.Pack{*p}
	default:
		var err error
		packs, err = evalpack.LoadBuiltInPacks()
		if err != nil {
			return err
		}
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	reports := make([]evalpack.PackReport, 0, len(packs))
	totalPassed := 0
	totalFailed := 0
	for _, p := range packs {
		rep := evalpack.RunPack(ctx, p)
		reports = append(reports, rep)
		totalPassed += rep.Passed
		totalFailed += rep.Failed
	}

	out := cmd.OutOrStdout()
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(reports); err != nil {
			return err
		}
	} else {
		for _, rep := range reports {
			_, _ = fmt.Fprintf(out, "Pack: %s (%d/%d passed)\n", rep.PackName, rep.Passed, rep.Total)
			for _, sc := range rep.Results {
				status := "PASS"
				if !sc.Passed {
					status = "FAIL"
				}
				_, _ = fmt.Fprintf(out, "  [%s] %s - %s\n", status, sc.ID, sc.Name)
				for _, f := range sc.Failures {
					_, _ = fmt.Fprintf(out, "         %s\n", f)
				}
			}
		}
	}

	if totalFailed > 0 {
		return fmt.Errorf("eval pack failed: %d scenario(s) failed, %d passed", totalFailed, totalPassed)
	}
	return nil
}
