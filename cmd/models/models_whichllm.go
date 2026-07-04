package models

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"github.com/spf13/cobra"

	"roboticus/internal/hostresources"
)

// whichllmArgs builds the uvx argument vector for a whichllm run budgeted to budgetGB, appending
// any operator-supplied passthrough flags. Pure + testable; the command wires it to exec. A
// budget below 1 is clamped so whichllm always gets a positive VRAM figure.
func whichllmArgs(budgetGB int, passthrough []string) []string {
	if budgetGB < 1 {
		budgetGB = 1
	}
	return append([]string{"whichllm@latest", "--vram", strconv.Itoa(budgetGB)}, passthrough...)
}

// availableRAMGiB returns the host's currently-available RAM in whole GiB — the MEASURED usable
// budget (under current contention), which is roboticus's edge over whichllm's own idle/total-RAM
// budgeting: it recommends for how the box is ACTUALLY used right now, not when idle.
func availableRAMGiB() int {
	snap := hostresources.Sample(context.Background())
	return int(snap.MemoryAvailableBytes / (1 << 30))
}

// newModelsWhichLLMCmd bridges to the external whichllm CLI (a hardware-aware, benchmark-ranked
// HuggingFace model selector) via uvx, budgeted to this host's measured available RAM. It is
// DISCOVERY beyond roboticus's curated catalog — the built-in setup + mechanic use the native
// catalog + RAM-fit ranking (no external dependency); this optional command reaches the broad
// benchmark-ranked universe when the operator wants to explore. Requires uv (uvx).
func newModelsWhichLLMCmd() *cobra.Command {
	var vramGB int
	cmd := &cobra.Command{
		Use:   "whichllm [-- extra whichllm flags]",
		Short: "Rank HuggingFace models for this host's measured available RAM (via external whichllm)",
		Long: "Runs the external whichllm CLI (uvx whichllm@latest) — a hardware-aware, benchmark-ranked\n" +
			"model selector — budgeted to this host's MEASURED available RAM (not idle total), so it\n" +
			"recommends for how the box is actually used. This is discovery BEYOND the curated catalog;\n" +
			"roboticus's own setup + mechanic use the native catalog ranking with no external dependency.\n" +
			"Requires uv (https://docs.astral.sh/uv/). Pass extra whichllm flags after `--`, e.g.\n" +
			"`roboticus models whichllm -- --fit gpu --context-length 32768`.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := exec.LookPath("uvx"); err != nil {
				return fmt.Errorf("uvx not found — install uv to use whichllm: https://docs.astral.sh/uv/getting-started/installation/")
			}
			budget := vramGB
			if budget <= 0 {
				budget = availableRAMGiB()
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Budgeting whichllm to this host's measured available RAM: ~%dGB (override with --vram).\n", budget)
			}
			run := exec.CommandContext(cmd.Context(), "uvx", whichllmArgs(budget, args)...)
			run.Stdout, run.Stderr, run.Stdin = os.Stdout, os.Stderr, os.Stdin
			if err := run.Run(); err != nil {
				return fmt.Errorf("whichllm run failed: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&vramGB, "vram", 0, "RAM budget in GB (0 = auto-detect this host's measured available RAM)")
	return cmd
}
