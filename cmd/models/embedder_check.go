package models

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
)

// modelsEmbedderCheckCmd is the release gate for the foundational embedder: it
// resolves and reachability-probes the configured embedder and exits non-zero
// unless a real semantic tier is available. Behavioral-correction guards run at
// "semantic" strength only with a working embedder; cutting a release on the
// n-gram floor ships weakened guards. CI cannot run this (no local Ollama), so
// it is a local pre-release gate the maintainer runs on a provisioned host.
var modelsEmbedderCheckCmd = &cobra.Command{
	Use:   "embedder-check",
	Short: "Release gate: verify a working semantic embedder is reachable (non-zero exit on the n-gram floor)",
	Long: "Resolves the configured embedding provider (local-first) and probes its reachability. " +
		"Exits 0 only when a real semantic embedder answers; otherwise exits non-zero with the reason, " +
		"so a release is not cut with behavioral correction silently degraded to the n-gram floor. " +
		"Run on a host with the local embedder provisioned (`roboticus models provision-embedder`); " +
		"CI does not run this gate because it has no local Ollama.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		_, tier := llm.BuildEmbedder(cmd.Context(), &cfg, 5*time.Second)
		if tier.Mode == llm.EmbedModeProvider {
			_ = printBenchmarkField(os.Stdout, "Embedder", fmt.Sprintf("semantic (%s / %s)", tier.Provider, tier.Model))
			// Runtime pin: the behavioral guard floors are calibrated against a
			// specific ollama runtime. Fail loud if the live runtime drifts (an
			// auto-update silently shifts nomic output past the floors — 2026-06-06
			// RCA). Only enforced for a local (ollama) provider with a pinned
			// expected version and a probeable URL.
			if want := strings.TrimSpace(cfg.Memory.ExpectedEmbedderRuntime); want != "" && tier.IsLocal && tier.URL != "" {
				got, perr := llm.ProbeOllamaVersion(cmd.Context(), tier.URL)
				if perr != nil {
					return fmt.Errorf("release gate FAIL: cannot probe embedder runtime version at %s: %w", tier.URL, perr)
				}
				_ = printBenchmarkField(os.Stdout, "Runtime", got)
				if got != want {
					return fmt.Errorf("release gate FAIL: embedder runtime %s != pinned %s — guard floors were calibrated against %s; recalibrate or pin the runtime (set memory.expected_embedder_runtime)", got, want, want)
				}
			}
			_ = printBenchmarkField(os.Stdout, "Gate", "PASS")
			return nil
		}
		detail := tier.Detail
		if detail == "" {
			detail = "no embedding provider configured"
		}
		return fmt.Errorf("release gate FAIL: no working semantic embedder (%s) — run `roboticus models provision-embedder`", detail)
	},
}
