package models

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/hardware"
	"roboticus/internal/hfcatalog"
)

// catalogSearchLimit caps HuggingFace search hits, matching the dashboard Catalog
// tab (handleCatalogSearchControl) so the CLI and UI surface the same result set.
const catalogSearchLimit = 24

// ggufFitRAMMultiplier is the rule-of-thumb total-RAM-to-model-file ratio for a GGUF
// to run comfortably: the weights must be resident PLUS headroom for the KV cache,
// context, and OS. ~1.3x total RAM per file byte is a conservative ADVISORY threshold
// (the "fits" annotation is guidance, not a hard gate — the operator decides).
const ggufFitRAMMultiplier = 1.3

// ggufFitsRAM reports whether a GGUF of fileSize bytes comfortably fits a host with
// totalRAMBytes, by the advisory headroom rule. Unknown size or RAM => not fitting
// (we do not claim a fit we cannot substantiate).
func ggufFitsRAM(fileSize int64, totalRAMBytes uint64) bool {
	if fileSize <= 0 || totalRAMBytes == 0 {
		return false
	}
	return float64(totalRAMBytes) >= float64(fileSize)*ggufFitRAMMultiplier
}

func humanGB(bytes int64) string {
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
}

var catalogFitsFlag bool

var modelsCatalogCmd = &cobra.Command{
	Use:   "catalog",
	Short: "Browse and install local chat models from the HuggingFace GGUF catalog",
	Long: "The CLI equivalent of the dashboard Models > Catalog tab: search HuggingFace for " +
		"GGUF chat models, list a repo's quant files with real sizes, and (install) pin one as " +
		"the local chat host. Shares the same backend (internal/hfcatalog) as the dashboard.",
}

var modelsCatalogSearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search the HuggingFace GGUF catalog",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		query := strings.TrimSpace(strings.Join(args, " "))
		results, err := hfcatalog.Search(cmd.Context(), nil, query, catalogSearchLimit)
		if err != nil {
			return fmt.Errorf("catalog search %q: %w", query, err)
		}
		if len(results) == 0 {
			_ = printBenchmarkField(os.Stdout, "Catalog", fmt.Sprintf("no GGUF repos found for %q", query))
			return nil
		}
		_ = printBenchmarkField(os.Stdout, "Catalog", fmt.Sprintf("%d results for %q (use `models catalog files <repo>` to list quants)", len(results), query))
		for _, m := range results {
			fmt.Fprintf(os.Stdout, "  %-52s  downloads=%-8d likes=%d\n", m.Repo, m.Downloads, m.Likes)
		}
		return nil
	},
}

var modelsCatalogFilesCmd = &cobra.Command{
	Use:   "files <repo>",
	Short: "List a repo's GGUF quant files with real sizes (and hardware fit with --fits)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		repo := strings.TrimSpace(args[0])
		files, err := hfcatalog.ListGGUFs(cmd.Context(), nil, repo)
		if err != nil {
			return fmt.Errorf("catalog files %q: %w", repo, err)
		}
		if len(files) == 0 {
			_ = printBenchmarkField(os.Stdout, "Catalog", fmt.Sprintf("no GGUF files found in %q", repo))
			return nil
		}

		var totalRAM uint64
		if catalogFitsFlag {
			cfg, cfgErr := cmdutil.LoadConfig()
			if cfgErr != nil {
				return cfgErr
			}
			totalRAM = hardware.Detect(cmd.Context(), &cfg).TotalRAMBytes
			_ = printBenchmarkField(os.Stdout, "Hardware", fmt.Sprintf("%.0f GB total RAM (fit is advisory, ~%.1fx headroom)", float64(totalRAM)/(1<<30), ggufFitRAMMultiplier))
		}

		_ = printBenchmarkField(os.Stdout, "Catalog", fmt.Sprintf("%d GGUF files in %s (smallest first) — install with `models catalog install %s --file <file>`", len(files), repo, repo))
		for _, f := range files {
			quant := f.Quant
			if quant == "" {
				quant = "-"
			}
			fit := ""
			if catalogFitsFlag {
				if ggufFitsRAM(f.Size, totalRAM) {
					fit = "  [fits]"
				} else {
					fit = "  [too large for this host]"
				}
			}
			fmt.Fprintf(os.Stdout, "  %-40s  %-10s %8s%s\n", f.File, quant, humanGB(f.Size), fit)
		}
		return nil
	},
}

func init() {
	modelsCatalogFilesCmd.Flags().BoolVar(&catalogFitsFlag, "fits", false, "annotate each file with whether it fits this host's RAM")
	modelsCatalogCmd.AddCommand(modelsCatalogSearchCmd, modelsCatalogFilesCmd)
}
