// Code organization: part of package models, split by responsibility (~500-line cap).
package models

import (
	"fmt"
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

		entries := db.ExerciseScorecard(cmd.Context(), store)
		baselines := llm.DeriveIntentBaselinesFromScorecard(entries)
		if len(baselines) == 0 {
			return fmt.Errorf("no measured baselines: the ExerciseScorecard is empty — run `roboticus models exercise <models>` first")
		}
		fmt.Print(formatBaselinesLiteral(baselines))
		return nil
	},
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
