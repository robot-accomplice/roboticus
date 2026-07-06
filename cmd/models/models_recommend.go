// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/modelbench"
)

// recommend flag state (see init below). The single "what should I run?" surface:
// default = benchmark evidence; --scan = probe configured providers; --discover =
// hardware-ranked HuggingFace discovery. Unifies the former suggest + whichllm
// commands so the hardware-aware ranking is not buried behind an obscure command.
var (
	recommendScan     bool
	recommendDiscover bool
	recommendVRAM     int
)

func init() {
	modelsRecommendCmd.Flags().BoolVar(&recommendScan, "scan", false,
		"probe configured providers, rank available models, and offer to apply a chain (was `models suggest`)")
	modelsRecommendCmd.Flags().BoolVar(&recommendDiscover, "discover", false,
		"discover installable HuggingFace models ranked for this host's measured RAM (was `models whichllm`; requires uv)")
	modelsRecommendCmd.Flags().IntVar(&recommendVRAM, "vram", 0,
		"RAM budget in GB for --discover (0 = auto-detect measured available RAM)")
}

// modelsRecommendCmd is the unified model-selection advisor — "what should I run on
// this box?" — across three horizons: recorded benchmark evidence (default), the
// configured-provider scan (--scan), and hardware-ranked HuggingFace discovery
// (--discover). It folds in the former `suggest` and `whichllm` commands.
var modelsRecommendCmd = &cobra.Command{
	Use:   "recommend [-- extra --discover flags]",
	Short: "Recommend what to run: benchmark evidence (default), provider scan (--scan), or hardware discovery (--discover)",
	Long: "The unified model-selection advisor. By DEFAULT it ranks the recorded per-(model, " +
		"intent) benchmark aggregates into up to three LOCAL and three CLOUD recommendations " +
		"per use-case (coding, general-purpose assistant, chat bot) — deterministic over existing " +
		"evidence, routing-neutral. With --scan it probes all configured providers and ranks the " +
		"available models by quality/locality/cost with an interactive apply (formerly `models " +
		"suggest`). With --discover it ranks installable HuggingFace models for this host's measured " +
		"available RAM via the external whichllm (formerly `models whichllm`; requires uv).",
	Args: cobra.ArbitraryArgs, // passthrough args for --discover
	RunE: func(cmd *cobra.Command, args []string) error {
		switch {
		case recommendScan:
			return runModelsSuggestScan(cmd, args)
		case recommendDiscover:
			return runWhichLLMDiscovery(cmd, recommendVRAM, args)
		}
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		entries, err := recommendScorecardEntries(cmd.Context(), cfg)
		if err != nil {
			return err
		}
		recommendations := modelbench.RecommendModelsByUseCase(entries, &cfg)
		if viper.GetBool("json") {
			cmdutil.PrintJSON(recommendations)
			return nil
		}
		renderRecommendations(recommendations)
		return nil
	},
}

// recommendScorecardEntries loads the persisted exercise scorecard. A missing
// database is not an error: it means no evidence yet, which the report surfaces
// honestly.
func recommendScorecardEntries(ctx context.Context, cfg core.Config) ([]db.ExerciseScorecardEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	store, closeStore, err := cmdutil.OpenStoreFromConfig(cfg, false)
	if err != nil {
		return nil, err
	}
	defer closeStore()
	if store == nil {
		return nil, nil
	}
	return db.ExerciseScorecard(ctx, store), nil
}

func renderRecommendations(recommendations []modelbench.UseCaseRecommendation) {
	fmt.Println()
	_ = printBenchmarkSectionTitle(os.Stdout, "Model recommendations by use-case")
	fmt.Println("  Deterministic ranking over recorded benchmark evidence. Static lock-in aid;")
	fmt.Println("  the dynamic router is unaffected.")

	for _, rec := range recommendations {
		fmt.Println()
		_ = printBenchmarkSectionTitle(os.Stdout, fmt.Sprintf("%s (%s)", rec.UseCase.String(), rec.UseCase.Description()))
		printRecommendationClass("LOCAL", rec.Local)
		printRecommendationClass("CLOUD", rec.Cloud)
	}
	fmt.Println()
}

func printRecommendationClass(label string, recs []modelbench.Recommendation) {
	fmt.Printf("  %s\n", label)
	if len(recs) == 0 {
		fmt.Println("    (no model has enough recorded evidence for this use-case)")
		return
	}
	rows := make([][]string, 0, len(recs))
	for i, r := range recs {
		grade := strings.TrimSpace(modelbench.FormatGradeAligned(r.Grade))
		rows = append(rows, []string{
			fmt.Sprintf("#%d", i+1),
			truncateBenchmarkField(r.Model, benchmarkModelColumnWidth),
			fmt.Sprintf("%.0f%%", r.Composite*100),
			fmt.Sprintf("%.0f%%", r.WeightedQuality*100),
			grade,
			formatBenchmarkAverageDuration(r.AvgLatencyMs),
		})
	}
	cmdutil.OutputTable([]string{"Rank", "Model", "Score", "Quality", "Grade", "Model Avg Time"}, rows)
}
