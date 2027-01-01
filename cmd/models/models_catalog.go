package models

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/catalog"
	"roboticus/internal/core"
	"roboticus/internal/hardware"
	"roboticus/internal/llm"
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

// catalogSource selects the discovery/download source for the catalog subcommands.
// Empty resolves to the default (HuggingFace); "huggingbay" uses Hugging Bay. Bound
// as a persistent flag so search, files, and install all honor it.
var catalogSource string

var modelsCatalogCmd = &cobra.Command{
	Use:   "catalog",
	Short: "Browse and install local chat models from the HuggingFace or Hugging Bay GGUF catalog",
	Long: "The CLI equivalent of the dashboard Models > Catalog tab: search a catalog source for " +
		"GGUF chat models, list a repo's quant files with real sizes, and (install) pin one as " +
		"the local chat host. Use --source to pick the source (huggingface, the default, or " +
		"huggingbay). Shares the same backend (internal/catalog) as the dashboard.",
}

var modelsCatalogSearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search the HuggingFace GGUF catalog",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		query := strings.TrimSpace(strings.Join(args, " "))
		src, err := catalog.ByName(catalogSource, nil)
		if err != nil {
			return err
		}
		results, err := src.Search(cmd.Context(), query, catalogSearchLimit)
		if err != nil {
			return fmt.Errorf("catalog search %q: %w", query, err)
		}
		if len(results) == 0 {
			_ = printBenchmarkField(os.Stdout, "Catalog", fmt.Sprintf("no GGUF repos found for %q", query))
			return nil
		}
		_ = printBenchmarkField(os.Stdout, "Catalog", fmt.Sprintf("%d results for %q (use `models catalog files <repo>` to list quants)", len(results), query))
		for _, m := range results {
			_, _ = fmt.Fprintf(os.Stdout, "  %-52s  downloads=%-8d likes=%d\n", m.Repo, m.Downloads, m.Likes)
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
		src, err := catalog.ByName(catalogSource, nil)
		if err != nil {
			return err
		}
		files, err := src.ListGGUFs(cmd.Context(), repo)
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

		_ = printBenchmarkField(os.Stdout, "Catalog", fmt.Sprintf("%d GGUF files in %s (smallest first); install with `models catalog install %s --file <file>`", len(files), repo, repo))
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
			_, _ = fmt.Fprintf(os.Stdout, "  %-40s  %-10s %8s%s\n", f.File, quant, humanGB(f.Size), fit)
		}
		return nil
	},
}

var catalogInstallFile string

var modelsCatalogInstallCmd = &cobra.Command{
	Use:   "install <repo>",
	Short: "Download a catalog GGUF, SHA-verify it, and pin it as the local chat host",
	Long: "Resolves a HuggingFace repo (or a specific --file quant, otherwise the preferred " +
		"quant) to a SHA-pinned spec, downloads it to the path the chat sidecar reads, verifies " +
		"it fail-closed by size then SHA256, and pins it as the local chat host. The same canonical " +
		"BYO-GGUF path as the dashboard Catalog Install. Takes effect on the next daemon start.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		repo := strings.TrimSpace(args[0])
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}

		src, err := catalog.ByName(catalogSource, nil)
		if err != nil {
			return err
		}
		var resolved catalog.GGUF
		if file := strings.TrimSpace(catalogInstallFile); file != "" {
			resolved, err = src.ResolveFile(ctx, repo, file)
		} else {
			resolved, err = src.Resolve(ctx, repo)
		}
		if err != nil {
			return fmt.Errorf("resolve %s: %w", repo, err)
		}
		_ = printBenchmarkField(os.Stdout, "Model", fmt.Sprintf("%s / %s (%s, %s)", resolved.Repo, resolved.File, resolved.Quant, humanGB(resolved.Size)))

		spec := llm.GGUFSpec{Repo: resolved.Repo, Revision: resolved.Revision, File: resolved.File, SHA256: resolved.SHA256, Size: resolved.Size, URL: resolved.URL}
		dest := llm.BundledGGUFPath(&cfg, spec)
		if valid, roErr := llm.EnsureGGUFCacheWritable(&cfg, spec); roErr != nil {
			return fmt.Errorf("download %s: %w", resolved.File, roErr)
		} else if !valid {
			// Timeout-free client: a multi-GB body read must not be aborted by a fixed
			// client timeout; cancellation rides on ctx (same contract as ProvisionGGUF).
			if err := llm.ProvisionGGUF(ctx, spec, dest, &http.Client{}, func(s string) {
				_ = printBenchmarkField(os.Stdout, "Download", s)
			}, nil); err != nil {
				return fmt.Errorf("download %s: %w", resolved.File, err)
			}
		}

		store, closeStore, _ := cmdutil.OpenStoreFromConfig(cfg, false)
		defer closeStore()
		var execer core.DBExecer
		if store != nil {
			execer = store
		}
		pin := core.GGUFSpecConfig{Repo: resolved.Repo, Revision: resolved.Revision, File: resolved.File, SHA256: resolved.SHA256, Size: resolved.Size, URL: resolved.URL}
		if _, err := core.SetLocalChatHostModel(ctx, execer, pin, llm.SidecarChatProviderName); err != nil {
			return fmt.Errorf("pin local chat host: %w", err)
		}
		_ = printBenchmarkField(os.Stdout, "Status", "downloaded, verified, and pinned as the local chat host")
		fmt.Println("Restart roboticus to bring up the newly pinned model.")
		return nil
	},
}

func init() {
	modelsCatalogCmd.PersistentFlags().StringVar(&catalogSource, "source", "", "catalog source: huggingface (default) or huggingbay")
	modelsCatalogFilesCmd.Flags().BoolVar(&catalogFitsFlag, "fits", false, "annotate each file with whether it fits this host's RAM")
	modelsCatalogInstallCmd.Flags().StringVar(&catalogInstallFile, "file", "", "install a specific GGUF file (quant) from the repo instead of the preferred one")
	modelsCatalogCmd.AddCommand(modelsCatalogSearchCmd, modelsCatalogFilesCmd, modelsCatalogInstallCmd)
}
