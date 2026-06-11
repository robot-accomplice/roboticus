package models

import (
	"os"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
)

// modelsProvisionEmbedderCmd pulls the local embedding model so behavioral
// correction runs at semantic strength instead of the n-gram floor. It is the
// opt-in counterpart to the daemon's boot-time reachability probe: the daemon
// reports and runs on the fallback when the model is missing; this command
// fixes that on demand without auto-pulling at boot. The pull itself is shared
// with POST /api/models/provision-embedder via llm.EnsureEmbeddingModel.
var modelsProvisionEmbedderCmd = &cobra.Command{
	Use:   "provision-embedder",
	Short: "Pull the local embedding model so behavioral correction runs at semantic strength",
	Long: "Resolves the configured local embedding provider (Ollama by default) and ensures " +
		"its embedding model is pulled. Behavioral-correction guards run at \"semantic\" strength " +
		"only when a local embedder is reachable with its model present; otherwise they fall back " +
		"to the deterministic n-gram floor. Cloud embedders need no pull and are rejected here.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		provider, model, err := llm.EnsureEmbeddingModel(cmd.Context(), &cfg, func(s string) {
			_ = printBenchmarkField(os.Stdout, "Pull", s)
		})
		if provider != "" {
			_ = printBenchmarkField(os.Stdout, "Provider", provider)
		}
		if model != "" {
			_ = printBenchmarkField(os.Stdout, "Model", model)
		}
		if err != nil {
			return err
		}
		_ = printBenchmarkField(os.Stdout, "Status", "provisioned")
		return nil
	},
}
