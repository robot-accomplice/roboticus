// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/modelbench"
	"roboticus/internal/textutil"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// suggestLess orders the recommendation chain. LOCAL-FIRST is the load-bearing
// rule: `suggest` is the COLD-START recommender, and on a fresh box no model has
// been measured — a cloud model's score is only an uncalibrated baseline PRIOR, so
// ranking it above a fitting local model defaults the user to PAID cloud on a
// guess. Local (free, private, fits) wins the primary slot; cloud falls to
// fallbacks. Real measurements live on the routing path, not here. Within a
// locality tier, order by composite score then name for stability.
func suggestLess(iLocal, jLocal bool, iScore, jScore float64, iName, jName string) bool {
	if iLocal != jLocal {
		return iLocal
	}
	if iScore != jScore {
		return iScore > jScore
	}
	return iName < jName
}

// runModelsSuggestScan probes configured providers, ranks available models by
// quality baseline + locality + cost, and offers to apply the chain to config.
// Folded into `models recommend --scan` (formerly the separate `suggest` command).
//
// The scoring and chain-selection policy lives in models_suggest_rank.go as pure
// functions: this used to be one 228-line function mixing probing, scoring,
// ranking, table rendering, a blocking fmt.Scanln and a three-way config
// mutation, which meant the part worth testing could not be reached without
// mocking terminal input.
func runModelsSuggestScan(cmd *cobra.Command, args []string) error {
	fmt.Println()
	fmt.Println("  Scanning for available models...")

	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}

	scorecardEntries, scorecardErr := recommendScorecardEntries(cmd.Context(), cfg)
	if scorecardErr != nil {
		fmt.Fprintf(os.Stderr, "warning: measured scorecard unavailable, treating models as unmeasured: %v\n", scorecardErr)
	}
	measuredByModel := aggregateMeasuredQuality(scorecardEntries)

	available, providerNames := scanAvailableModels(cfg, measuredByModel)
	if providerNames == nil {
		fmt.Println("  No providers configured. Nothing to suggest.")
		return nil
	}
	if len(available) == 0 {
		fmt.Println("  No models discovered from any provider.")
		return nil
	}

	_ = printBenchmarkSectionTitle(os.Stdout, "Recommendation scan")
	_ = printBenchmarkField(os.Stdout, "Models", fmt.Sprintf("%d", len(available)))
	_ = printBenchmarkField(os.Stdout, "Providers", strings.Join(providerNames, ", "))

	ranked := scoreAndRankModels(available)
	chain := selectFallbackChain(ranked, recommendedChainLength)
	presentRecommendation(ranked, chain)

	chainNames := make([]string, len(chain))
	for i, m := range chain {
		chainNames[i] = m.name
	}
	applyUserChoice(cmd, cfg, readSuggestChoice(), chainNames)
	fmt.Println()
	return nil
}

// scanAvailableModels probes every configured provider and returns what each one
// actually serves, with the locality, cost, and measured quality facts ranking
// needs. A nil providerNames means no providers are configured at all, which is
// a different outcome from providers that served nothing.
func scanAvailableModels(cfg core.Config, measuredByModel map[string]measuredQualityInfo) (available []modelEntry, providerNames []string) {
	providers := providerURLsFromCore(cfg)
	if len(providers) == 0 {
		return nil, nil
	}
	providerNames = make([]string, 0, len(providers))
	pricing, err := core.LoadPricing(core.ConfigDir())
	if err != nil {
		// Suggestion ranking is advisory, so a bad pricing file must not stop the scan -- but it
		// must not silently rank every paid provider as free either. Unpriced providers simply
		// carry no cost signal below.
		fmt.Fprintf(os.Stderr, "warning: provider pricing unavailable, cost ranking omitted: %v\n", err)
	}
	for provName, provURL := range providers {
		providerNames = append(providerNames, provName)
		isLocal := false
		costRate := 0.0
		if provider, ok := cfg.Providers[provName]; ok {
			isLocal = provider.IsLocal
		}
		// Rate from the pricing catalog, never from the provider block: the block is the surface
		// that shadowed every shipped rate to zero on live instances, which would rank every
		// paid provider as free here too.
		if _, out, ok := pricing.For(provName); ok {
			costRate = out
		}
		for _, m := range probeProvider(provName, provURL) {
			fullName := provName + "/" + m
			available = append(available, modelEntry{
				name:     fullName,
				local:    isLocal,
				costRate: costRate,
				measured: measuredByModel[fullName],
			})
		}
	}
	return available, providerNames
}

// presentRecommendation renders the chain and the reason each model earned its
// slot. ranked is the full scan, used only for the not-shown count.
func presentRecommendation(ranked, chain []modelEntry) {
	_ = printBenchmarkSectionTitle(os.Stdout, "Recommended fallback chain")
	var recommendationRows [][]string
	for i, m := range chain {
		role := "fallback"
		if i == 0 {
			role = "primary"
		}
		recommendationRows = append(recommendationRows, []string{role, m.name, suggestRationale(m)})
	}
	cmdutil.OutputTable([]string{"Role", "Model", "Rationale"}, recommendationRows)

	if remaining := len(ranked) - len(chain); remaining > 0 {
		_ = printBenchmarkField(os.Stdout, "Not shown", fmt.Sprintf("%d lower-quality or unevaluated model(s)", remaining))
	}
	if !hasMeasuredModels(ranked) {
		_ = printBenchmarkField(os.Stdout, "Advisory", unmeasuredExerciseAdvice(ranked))
	}
	fmt.Println()
}

// suggestRationale states why a model earned its slot, in the operator's terms:
// where it runs, what it costs, and whether it has real measured evidence.
func suggestRationale(m modelEntry) string {
	locality := "Cloud"
	if m.local {
		locality = "Local"
	}
	costLabel := "unpriced"
	if m.local {
		costLabel = "free local"
	} else if m.costRate > 0 {
		costLabel = fmt.Sprintf("$%.6f/tok", m.costRate)
	}
	if !m.measured.known {
		return fmt.Sprintf("%s; %s; unmeasured: run 'roboticus models exercise %s'",
			locality, costLabel, m.name)
	}
	rationale := fmt.Sprintf("%s; %s; measured quality %.0f%% (%d obs)",
		locality, costLabel, m.measured.avgQuality*100, m.measured.observations)
	best := strings.ToLower(m.measured.bestIntent)
	worst := strings.ToLower(m.measured.worstIntent)
	if best == "" || best == worst {
		return rationale
	}
	return rationale + fmt.Sprintf("; strongest %s (%.0f%%), weakest %s (%.0f%%)",
		best, m.measured.bestQuality*100, worst, m.measured.worstQuality*100)
}

// readSuggestChoice prints the menu and blocks on the operator. Isolated so the
// scoring and chain policy above it stay reachable without terminal input.
func readSuggestChoice() string {
	fmt.Println("  [A] Apply to config (replace current primary + fallbacks)")
	fmt.Println("  [M] Merge with config (keep current primary, add as fallbacks)")
	fmt.Println("  [T] Show TOML snippet only")
	fmt.Println("  [N] Cancel (default)")
	fmt.Println()
	fmt.Print("  Choice [A/M/T/N] (default N): ")

	var input string
	if _, err := fmt.Scanln(&input); err != nil && err.Error() != "unexpected newline" {
		input = "n"
	}
	return strings.ToLower(strings.TrimSpace(input))
}

// applyUserChoice performs the operator's selection. Anything unrecognized
// cancels: a mistyped key must never mutate the model chain.
func applyUserChoice(cmd *cobra.Command, cfg core.Config, choice string, chainNames []string) {
	switch choice {
	case "a", "apply":
		_, err := applyModelChainConfig(cmd.Context(), cfg, chainNames[0], chainNames[1:])
		reportChainConfigResult(err, fmt.Sprintf("primary=%s, %d fallback(s)", chainNames[0], len(chainNames)-1))

	case "m", "merge":
		primary, merged := mergeModelChain(cfg.Models.Primary, cfg.Models.Fallback, chainNames)
		_, err := applyModelChainConfig(cmd.Context(), cfg, primary, merged)
		reportChainConfigResult(err, fmt.Sprintf("primary=%s (kept), %d total fallback(s)", primary, len(merged)))

	case "t", "toml":
		fmt.Println()
		fmt.Println("  [models]")
		fmt.Printf("  primary = %q\n", chainNames[0])
		if len(chainNames) > 1 {
			var fbs []string
			for _, name := range chainNames[1:] {
				fbs = append(fbs, fmt.Sprintf("%q", name))
			}
			fmt.Printf("  fallbacks = [%s]\n", strings.Join(fbs, ", "))
		}

	default:
		fmt.Println("  Cancelled.")
	}
}

// reportChainConfigResult prints the outcome of a config write. A failure is
// stated as a failure -- the operator must not be told the chain changed when
// it did not.
func reportChainConfigResult(err error, successDetail string) {
	if err != nil {
		_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("update failed: %v", err))
		return
	}
	_ = printBenchmarkField(os.Stdout, "Config", successDetail)
	_ = printBenchmarkField(os.Stdout, "Next step", "Restart roboticus to pick up the new model chain.")
}

var modelsResetCmd = &cobra.Command{
	Use:   "reset [model]",
	Short: "Reset persisted exercise scorecard evidence for a model (or all models)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()

		model := ""
		if len(args) > 0 {
			model = strings.TrimSpace(args[0])
		}
		cleared, err := resetExerciseScorecard(cmd.Context(), store, model)
		if err != nil {
			return err
		}
		target := "all models"
		if model != "" {
			target = model
		}
		fmt.Printf("Cleared %d persisted exercise scorecard row(s) for %s.\n", cleared, target)
		return nil
	},
}

var modelsRescoreCmd = &cobra.Command{
	Use:   "rescore [model...]",
	Short: "Rescore persisted exercise rows using the current benchmark rubric",
	Long: `Recompute quality/pass values for persisted exercise rows using the
current scoring regime. This exists so benchmark-rubric changes do not force
blind reruns when raw prompt/response artifacts are already stored.

Examples:
  roboticus models rescore --dry-run
  roboticus models rescore moonshot/kimi-k2.6
 roboticus models rescore --run-id <run_id>`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		runID, _ := cmd.Flags().GetString("run-id")
		dryRun, _ := cmd.Flags().GetBool("dry-run")

		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()

		result, err := modelbench.RescoreExerciseResults(cmd.Context(), store, modelbench.RescoreRequest{
			Models: args,
			RunID:  runID,
			DryRun: dryRun,
		})
		if err != nil {
			return fmt.Errorf("rescore exercise rows: %w", err)
		}

		regime := result.ScoringRegime
		if regime == "" {
			regime = "current"
		}

		_ = printBenchmarkSectionTitle(os.Stdout, "Rescore summary")
		_ = printBenchmarkField(os.Stdout, "Rows", fmt.Sprintf("%d persisted exercise row(s)", result.TotalRows))
		_ = printBenchmarkField(os.Stdout, "Regime", regime)
		if dryRun {
			_ = printBenchmarkField(os.Stdout, "Dry run", fmt.Sprintf("%d quality change(s), %d pass flip(s), 0 rows updated", result.QualityChanged, result.PassFlips))
		} else {
			_ = printBenchmarkField(os.Stdout, "Updated", fmt.Sprintf("%d quality change(s), %d pass flip(s), %d row(s) updated", result.QualityChanged, result.PassFlips, result.Updated))
		}
		if result.EvidenceReaped > 0 {
			_ = printBenchmarkField(os.Stdout, "Kept", fmt.Sprintf("%d row(s) at their original grade: retention has deleted the turns they were graded on", result.EvidenceReaped))
		}

		if len(result.PreviewChanges) > 0 {
			var rows [][]string
			for _, entry := range result.PreviewChanges {
				prompt := entry.Prompt
				if len(prompt) > 72 {
					prompt = textutil.TruncateBytes(prompt, 72) + "..."
				}
				rows = append(rows, []string{
					entry.Model,
					fmt.Sprintf("%.2f -> %.2f", entry.OldQuality, entry.NewQuality),
					fmt.Sprintf("%v -> %v", entry.OldPassed, entry.NewPassed),
					prompt,
				})
			}
			cmdutil.OutputTable([]string{"Model", "Quality", "Passed", "Prompt"}, rows)
		}
		return nil
	},
}
