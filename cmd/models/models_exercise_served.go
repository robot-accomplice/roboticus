package models

import (
	"context"
	"fmt"
	"io"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// verifyExerciseServedModels refuses the run before any row is written when a local server is not
// serving the model a label names. Every row is attributed to its label, so a mismatch makes the
// whole run describe the wrong model (2026-11-24: loyd rows labelled k2-horizon-1b-q8 were
// answered by gemma-4-12b). Local plans run one at a time on one server, so checking them all
// before the lanes start is the same as checking each one before it runs, and it fails before
// hours are spent. It prints one "wanted / served" line per checked label.
func verifyExerciseServedModels(ctx context.Context, w io.Writer, cfg *core.Config, localPlans []exerciseModelPlan) error {
	labels := make([]string, 0, len(localPlans))
	for _, plan := range localPlans {
		labels = append(labels, plan.Model)
	}
	bindings, err := llm.VerifyLocalServedModels(ctx, cfg, labels)
	for _, b := range bindings {
		_, _ = fmt.Fprintf(w, "  local model check: wanted %s, served %s\n", b.Label, b.Served)
	}
	return err
}
