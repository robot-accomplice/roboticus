// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"sort"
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

var modelsSuggestCmd = &cobra.Command{
	Use:   "suggest",
	Short: "Scan providers and recommend an optimal model chain with quality rationale",
	Long: `Suggest probes all configured providers for available models, scores them
using quality baselines, locality, and cost, then presents an interactive
recommendation with rationale for each model. You can apply the suggestion
directly to your config, merge it with existing fallbacks, or copy a TOML snippet.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println()
		fmt.Println("  Scanning for available models...")

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}

		providers := providerURLsFromCore(cfg)
		if len(providers) == 0 {
			fmt.Println("  No providers configured. Nothing to suggest.")
			return nil
		}

		type modelEntry struct {
			name     string
			local    bool
			costRate float64
			quality  llm.BaselineQualityInfo
			score    float64 // composite ranking score
		}
		var available []modelEntry
		providerNames := make([]string, 0, len(providers))

		for provName, provURL := range providers {
			providerNames = append(providerNames, provName)
			models := probeProvider(provName, provURL)
			isLocal := false
			costRate := 0.0
			if provider, ok := cfg.Providers[provName]; ok {
				isLocal = provider.IsLocal
				costRate = provider.CostPerOutputToken
			}
			for _, m := range models {
				fullName := provName + "/" + m
				qi := llm.LookupBaselineQuality(fullName)
				available = append(available, modelEntry{
					name:     fullName,
					local:    isLocal,
					costRate: costRate,
					quality:  qi,
				})
			}
		}

		if len(available) == 0 {
			fmt.Println("  No models discovered from any provider.")
			return nil
		}

		_ = printBenchmarkSectionTitle(os.Stdout, "Recommendation scan")
		_ = printBenchmarkField(os.Stdout, "Models", fmt.Sprintf("%d", len(available)))
		_ = printBenchmarkField(os.Stdout, "Providers", strings.Join(providerNames, ", "))

		// Compute composite score: quality baseline + locality bonus - cost penalty.
		maxCost := 0.0
		for _, m := range available {
			if m.costRate > maxCost {
				maxCost = m.costRate
			}
		}
		for i := range available {
			m := &available[i]
			// Base quality: known baseline or unknown penalty.
			if m.quality.Known {
				m.score = m.quality.AvgQuality
			} else {
				m.score = 0.30 // unknown model penalty
			}
			// Locality bonus: local models are free and private.
			if m.local {
				m.score += 0.15
			}
			// Cost penalty: normalize to 0-0.2 range.
			if maxCost > 0 && m.costRate > 0 {
				m.score -= (m.costRate / maxCost) * 0.20
			}
		}

		// Sort by composite score descending.
		sort.Slice(available, func(i, j int) bool {
			return suggestLess(available[i].local, available[j].local, available[i].score, available[j].score, available[i].name, available[j].name)
		})

		// Recommend top models, ensuring at least one cloud model for resilience.
		maxChain := 6
		if len(available) < maxChain {
			maxChain = len(available)
		}
		chain := available[:maxChain]

		// Check diversity: if all are local, swap the last for the best cloud model.
		allLocal := true
		for _, m := range chain {
			if !m.local {
				allLocal = false
				break
			}
		}
		if allLocal && len(available) > maxChain {
			for _, m := range available[maxChain:] {
				if !m.local {
					chain[maxChain-1] = m
					break
				}
			}
		}

		_ = printBenchmarkSectionTitle(os.Stdout, "Recommended fallback chain")
		var recommendationRows [][]string
		for i, m := range chain {
			role := "fallback"
			if i == 0 {
				role = "primary"
			}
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

			qualityLabel := "No baseline"
			if m.quality.Known {
				qualityLabel = fmt.Sprintf("%.2f (%s)", m.quality.AvgQuality, llm.BaselinePriorLabel)
			}

			rationale := fmt.Sprintf("%s; %s; quality %s", locality, costLabel, qualityLabel)
			if m.quality.Known {
				best := strings.ToLower(m.quality.BestIntent)
				worst := strings.ToLower(m.quality.WorstIntent)
				if best == worst {
					rationale += "; even performance across intent classes"
				} else {
					bestQ := m.quality.ByIntent[m.quality.BestIntent]
					worstQ := m.quality.ByIntent[m.quality.WorstIntent]
					rationale += fmt.Sprintf("; strongest %s (%.0f%%), weakest %s (%.0f%%)", best, bestQ*100, worst, worstQ*100)
				}
			} else {
				rationale += fmt.Sprintf("; no evaluation data, run 'roboticus models exercise %s'", m.name)
			}
			recommendationRows = append(recommendationRows, []string{role, m.name, rationale})
		}
		cmdutil.OutputTable([]string{"Role", "Model", "Rationale"}, recommendationRows)

		remaining := len(available) - len(chain)
		if remaining > 0 {
			_ = printBenchmarkField(os.Stdout, "Not shown", fmt.Sprintf("%d lower-quality or unevaluated model(s)", remaining))
		}
		fmt.Println()

		// Interactive menu.
		fmt.Println("  [A] Apply to config (replace current primary + fallbacks)")
		fmt.Println("  [M] Merge with config (keep current primary, add as fallbacks)")
		fmt.Println("  [T] Show TOML snippet only")
		fmt.Println("  [N] Cancel")
		fmt.Println()
		fmt.Print("  Choice [A/M/T/N]: ")

		var input string
		if _, err := fmt.Scanln(&input); err != nil && err.Error() != "unexpected newline" {
			input = "n"
		}
		choice := strings.ToLower(strings.TrimSpace(input))

		chainNames := make([]string, len(chain))
		for i, m := range chain {
			chainNames[i] = m.name
		}

		switch choice {
		case "a", "apply":
			if _, err := applyModelChainConfig(cmd.Context(), cfg, chainNames[0], chainNames[1:]); err != nil {
				_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("update failed: %v", err))
			} else {
				_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("primary=%s, %d fallback(s)", chainNames[0], len(chainNames)-1))
				_ = printBenchmarkField(os.Stdout, "Next step", "Restart roboticus to pick up the new model chain.")
			}

		case "m", "merge":
			// Fetch current config to preserve existing primary.
			currentPrimary := cfg.Models.Primary
			currentFallbacks := append([]string(nil), cfg.Models.Fallback...)
			if currentPrimary == "" {
				currentPrimary = chainNames[0]
			}
			// Append new models that aren't already in the chain.
			existing := map[string]bool{currentPrimary: true}
			for _, f := range currentFallbacks {
				existing[f] = true
			}
			merged := append([]string{}, currentFallbacks...)
			for _, name := range chainNames {
				if !existing[name] {
					merged = append(merged, name)
					existing[name] = true
				}
			}
			if _, err := applyModelChainConfig(cmd.Context(), cfg, currentPrimary, merged); err != nil {
				_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("update failed: %v", err))
			} else {
				_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("primary=%s (kept), %d total fallback(s)", currentPrimary, len(merged)))
				_ = printBenchmarkField(os.Stdout, "Next step", "Restart roboticus to pick up the new model chain.")
			}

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
		fmt.Println()
		return nil
	},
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

		if len(result.PreviewChanges) > 0 {
			var rows [][]string
			for _, entry := range result.PreviewChanges {
				prompt := entry.Prompt
				if len(prompt) > 72 {
					prompt = prompt[:72] + "..."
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
