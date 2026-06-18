// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"errors"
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

// modelsRecommendCmd turns the recorded benchmark scorecard into a decision:
// up to three LOCAL and three CLOUD model picks per use-case (coding /
// general-purpose assistant / chat bot). The ranking is deterministic and
// ROUTING-NEUTRAL — it does not change the dynamic router; it is a static aid
// for operators who want to LOCK to a single model for a known workload.
var modelsRecommendCmd = &cobra.Command{
	Use:   "recommend",
	Short: "Recommend models per use-case from recorded benchmark evidence",
	Long: "Ranks the recorded per-(model, intent) benchmark aggregates into up to three " +
		"LOCAL and three CLOUD recommendations per use-case (coding, general-purpose " +
		"assistant, chat bot). Deterministic over existing evidence — no model is asked, " +
		"no benchmark is run, and the dynamic router is not changed. Models without enough " +
		"recorded observations on a use-case's key intents are omitted rather than guessed.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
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
	if strings.TrimSpace(cfg.Database.Path) == "" {
		return nil, nil
	}
	if _, err := os.Stat(cfg.Database.Path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read model scorecard database: %w", err)
	}
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		return nil, fmt.Errorf("open model scorecard database: %w", err)
	}
	defer func() { _ = store.Close() }()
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
