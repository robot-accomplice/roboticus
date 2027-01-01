// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

var modelsRemoveCmd = &cobra.Command{
	Use:     "remove <model>",
	Aliases: []string{"delete"},
	Short:   "Remove a model from routing configuration",
	Long: `Remove a model from the configured primary/fallback routing chain and clear
per-model settings (policy, role eligibility, overrides, timeouts).

If the removed model is the current primary, the first fallback is promoted.
At least one model must remain configured.

The change takes effect on the next daemon start.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		model := strings.TrimSpace(args[0])
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		store, closeStore, _ := cmdutil.OpenStoreFromConfig(cfg, false)
		defer closeStore()

		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		var execer core.DBExecer
		if store != nil {
			execer = store
		}
		if resolved := resolveRoutingModelName(cfg, model); resolved != "" {
			model = resolved
		}
		path, err := core.RemoveModelFromRouting(ctx, execer, model)
		if err != nil {
			if errors.Is(err, core.ErrNotFound) && store != nil && scorecardHasModel(cmd.Context(), store, model) {
				return fmt.Errorf("%w: model %q is not in routing configuration (scorecard evidence exists); use `roboticus models reset %s` to clear exercise history", core.ErrNotFound, model, model)
			}
			return err
		}
		fmt.Printf("Removed %q from routing configuration (%s).\n", model, path)
		fmt.Println("Restart roboticus to pick up the updated model chain.")
		return nil
	},
}

func scorecardHasModel(ctx context.Context, store *db.Store, model string) bool {
	if store == nil || strings.TrimSpace(model) == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, entry := range db.ExerciseScorecard(ctx, store) {
		if llm.ModelSpecsMatch(entry.Model, model) {
			return true
		}
	}
	return false
}

// resolveRoutingModelName maps a user-supplied model argument to the exact
// configured spelling (alias-aware) so the core removal can match on `==`. The
// candidate order sets priority: a routing-chain spelling wins over a key that
// only appears in per-model settings.
func resolveRoutingModelName(cfg core.Config, input string) string {
	input = strings.TrimSpace(input)
	if input == "" {
		return ""
	}
	candidates := configuredRoutingModels(cfg)
	for model := range cfg.Models.Policy {
		candidates = append(candidates, model)
	}
	for model := range cfg.Models.RoleEligibility {
		candidates = append(candidates, model)
	}
	for model := range cfg.Models.ModelOverrides {
		candidates = append(candidates, model)
	}
	for model := range cfg.Models.Timeouts {
		candidates = append(candidates, model)
	}
	candidates = append(candidates, cfg.Models.Routing.BlockedModels...)
	if canary := strings.TrimSpace(cfg.Models.Routing.CanaryModel); canary != "" {
		candidates = append(candidates, canary)
	}
	for _, candidate := range candidates {
		if llm.ModelSpecsMatch(candidate, input) {
			return candidate
		}
	}
	return ""
}
