// Code organization: part of package models, split by responsibility (~500-line cap).
package models

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// modelsReseedBaselinesCmd reads the through-framework ExerciseScorecard and emits a
// ready-to-paste Go literal for llm.CommonIntentBaselines (the SHIPPED router
// cold-start priors). This is the missing turnkey seam for re-seeding measured
// priors: DeriveIntentBaselinesFromScorecard was previously test-only, forcing
// hand-transcription of measured numbers into internal/llm/exercise_baselines.go.
// Workflow: `roboticus models exercise <models>` to populate the scorecard, then
// `roboticus models reseed-baselines` and paste its output over the
// CommonIntentBaselines var. Measured-only, never guessed (the empty default is the
// honest cold-start; this replaces it with evidence, not folklore).
var modelsReseedBaselinesCmd = &cobra.Command{
	Use:   "reseed-baselines",
	Short: "Emit measured CommonIntentBaselines (Go literal) from the ExerciseScorecard",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		store, closeStore, err := cmdutil.OpenRuntimeStore(&cfg)
		if err != nil {
			return err
		}
		defer closeStore()

		excludeRaw, _ := cmd.Flags().GetString("exclude-provider")
		excludeProviders := tokenizeCSV(excludeRaw)
		entries := db.ExerciseScorecard(cmd.Context(), store)
		baselines := llm.DeriveIntentBaselinesFromScorecard(entries)
		// Drop zero-quality rows: a 0.0 comes from a failed/errored run (e.g. an
		// unfunded or unreachable provider whose every prompt errored), not a real
		// measurement. A 0.0 cold-start prior is actively misleading — it tells the
		// router the model is worthless — which is exactly the "folklore is worse
		// than nothing" rationale that purged the old hand-guessed baselines. Skip
		// them and report the count (no silent caps). --exclude-provider drops whole
		// providers (e.g. deployment-specific local tags) the operator does not want
		// shipped as cold-start priors.
		kept := make([]llm.IntentBaseline, 0, len(baselines))
		droppedZero, droppedProvider := 0, 0
		for _, b := range baselines {
			if b.Quality <= 0 {
				droppedZero++
				continue
			}
			if providerExcluded(b.Model, excludeProviders) {
				droppedProvider++
				continue
			}
			kept = append(kept, b)
		}
		if droppedZero > 0 {
			fmt.Fprintf(os.Stderr, "[reseed-baselines] dropped %d zero-quality row(s) (failed/unfunded runs are not shippable priors)\n", droppedZero)
		}
		if droppedProvider > 0 {
			fmt.Fprintf(os.Stderr, "[reseed-baselines] dropped %d row(s) from excluded provider(s): %s\n", droppedProvider, strings.Join(excludeProviders, ", "))
		}
		if len(kept) == 0 {
			return fmt.Errorf("no measured baselines: the ExerciseScorecard has no non-zero rows — run `roboticus models exercise <models>` first")
		}
		fmt.Print(formatBaselinesLiteral(kept))
		return nil
	},
}

// tokenizeCSV splits a comma-separated flag value into trimmed, lowercased,
// non-empty tokens.
func tokenizeCSV(raw string) []string {
	var out []string
	for _, t := range strings.Split(raw, ",") {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// providerExcluded reports whether model's provider prefix (before the first "/")
// is in the exclude list.
func providerExcluded(model string, exclude []string) bool {
	if len(exclude) == 0 {
		return false
	}
	provider := strings.ToLower(model)
	if i := strings.Index(provider, "/"); i >= 0 {
		provider = provider[:i]
	}
	for _, e := range exclude {
		if provider == e {
			return true
		}
	}
	return false
}

// formatBaselinesLiteral renders measured baselines as the exact Go literal for the
// CommonIntentBaselines var, in a deterministic (model, then intent class) order so
// re-runs produce a stable, reviewable diff. Pure (no I/O) so it is unit-testable.
func formatBaselinesLiteral(baselines []llm.IntentBaseline) string {
	sorted := append([]llm.IntentBaseline(nil), baselines...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Model != sorted[j].Model {
			return sorted[i].Model < sorted[j].Model
		}
		return sorted[i].IntentClass < sorted[j].IntentClass
	})
	var b strings.Builder
	b.WriteString("// CommonIntentBaselines: MEASURED per-(model, intent) cold-start priors derived\n")
	b.WriteString("// from a through-framework `models exercise` run via `models reseed-baselines`.\n")
	b.WriteString("var CommonIntentBaselines = []IntentBaseline{\n")
	for _, e := range sorted {
		fmt.Fprintf(&b, "\t{Model: %q, IntentClass: %q, Quality: %.4f},\n", e.Model, e.IntentClass, e.Quality)
	}
	b.WriteString("}\n")
	return b.String()
}
