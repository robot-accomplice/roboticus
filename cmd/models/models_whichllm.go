package models

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"roboticus/internal/core"
	"strconv"

	"github.com/spf13/cobra"

	hostsampler "roboticus/internal/hostresources/sampler"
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
	snap := hostsampler.Sample(context.Background())
	return int(snap.MemoryAvailableBytes / (1 << 30))
}

// runWhichLLMDiscovery bridges to the external whichllm CLI (a hardware-aware,
// benchmark-ranked HuggingFace model selector) via uvx, budgeted to this host's
// measured available RAM. It is DISCOVERY beyond roboticus's curated catalog —
// the built-in setup + mechanic use the native catalog + RAM-fit ranking (no
// external dependency); this reaches the broad benchmark-ranked universe when the
// operator wants to explore. Requires uv (uvx). Folded into `models recommend
// --discover` so the hardware-aware ranking is not buried behind a separate command.
func runWhichLLMDiscovery(cmd *cobra.Command, vramGB int, passthrough []string) error {
	if _, err := exec.LookPath("uvx"); err != nil {
		return fmt.Errorf("uvx not found; install uv to use --discover: https://docs.astral.sh/uv/getting-started/installation/")
	}
	budget := vramGB
	if budget <= 0 {
		budget = availableRAMGiB()
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Budgeting whichllm to this host's measured available RAM: ~%dGB (override with --vram).\n", budget)
	}
	run := exec.CommandContext(cmd.Context(), core.ResolveSystemBinary("uvx"), whichllmArgs(budget, passthrough)...)
	run.Stdout, run.Stderr, run.Stdin = os.Stdout, os.Stderr, os.Stdin
	if err := run.Run(); err != nil {
		return fmt.Errorf("whichllm run failed: %w", err)
	}
	return nil
}
