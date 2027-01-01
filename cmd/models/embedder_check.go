package models

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/llm"
)

// modelsEmbedderCheckCmd is the release gate for the foundational embedder: it
// resolves and reachability-probes the configured embedder and exits non-zero
// unless a real semantic tier is available. Behavioral-correction guards run at
// "semantic" strength only with a working embedder; cutting a release on the
// n-gram floor ships weakened guards. CI cannot run this (no local Ollama), so
// it is a local pre-release gate the maintainer runs on a provisioned host.
var modelsEmbedderCheckCmd = &cobra.Command{
	Use:   "embedder-check [--hold -- command [args...]]",
	Short: "Release gate: verify a working semantic embedder is reachable (non-zero exit on the n-gram floor)",
	Long: "Resolves the configured embedding provider (local-first) and probes its reachability. " +
		"Exits 0 only when a real semantic embedder answers; otherwise exits non-zero with the reason, " +
		"so a release is not cut with behavioral correction silently degraded to the n-gram floor. " +
		"Run on a host with the local embedder provisioned (`roboticus models provision-embedder`); " +
		"CI does not run this gate because it has no local Ollama.",
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		hold, _ := cmd.Flags().GetBool("hold")
		if hold != (len(args) > 0) {
			return fmt.Errorf("--hold needs a command after --, and a command needs --hold")
		}
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		if hold {
			return runWithBundledEmbedder(cmd, &cfg, args)
		}
		_, tier := llm.BuildEmbedder(cmd.Context(), &cfg, 5*time.Second)
		if tier.Mode == llm.EmbedModeProvider {
			_ = printBenchmarkField(os.Stdout, "Embedder", fmt.Sprintf("semantic (%s / %s)", tier.Provider, tier.Model))
			// Runtime pin: operator-owned Ollama embedders expose /api/version and
			// can drift under an auto-updater. The bundled llama.cpp sidecar is
			// pinned by GGUF hash instead and intentionally does not speak that API.
			if want := strings.TrimSpace(cfg.Memory.ExpectedEmbedderRuntime); embedderCheckRequiresRuntimeVersionProbe(want, tier) {
				got, perr := llm.ProbeOllamaVersion(cmd.Context(), tier.URL)
				if perr != nil {
					return fmt.Errorf("release gate FAIL: cannot probe embedder runtime version at %s: %w", tier.URL, perr)
				}
				_ = printBenchmarkField(os.Stdout, "Runtime", got)
				if got != want {
					return fmt.Errorf("release gate FAIL: embedder runtime %s != pinned %s; guard floors were calibrated against %s; recalibrate or pin the runtime (set memory.expected_embedder_runtime)", got, want, want)
				}
			}
			_ = printBenchmarkField(os.Stdout, "Gate", "PASS")
			return nil
		}
		if embedderCheckShouldLaunchBundled(llm.EffectiveEmbeddingEngine(&cfg), tier) {
			// Nothing answered for the configured bundled engine: use a live sidecar if one turns up
			// on the port, else start the provisioned one, validate it, and stop it.
			lease, err := daemon.EnsureBundledEmbedder(cmd.Context(), &cfg)
			if err != nil {
				return fmt.Errorf("release gate FAIL: %w; run `roboticus models provision-embedder`", err)
			}
			defer lease.Release()
			_ = printBenchmarkField(os.Stdout, "Embedder", "semantic (bundled sidecar, "+embedderLeaseOrigin(lease)+")")
			_ = printBenchmarkField(os.Stdout, "Gate", "PASS")
			return nil
		}
		detail := tier.Detail
		if detail == "" {
			detail = "no embedding provider configured"
		}
		return fmt.Errorf("release gate FAIL: no working semantic embedder (%s); run `roboticus models provision-embedder`", detail)
	},
}

func embedderCheckRequiresRuntimeVersionProbe(expectedRuntime string, tier llm.EmbeddingTier) bool {
	return strings.TrimSpace(expectedRuntime) != "" &&
		tier.Mode == llm.EmbedModeProvider &&
		tier.IsLocal &&
		tier.URL != "" &&
		tier.Provider != llm.BundledEmbedderProviderName
}

// embedderCheckShouldLaunchBundled reports whether embedder-check must start the bundled embedder
// itself: the operator configured the bundled engine and nothing answers. A reachable embedder (a
// running daemon's sidecar) is used as it is, and another engine never gets a bundled pass.
func embedderCheckShouldLaunchBundled(engine llm.EngineKind, tier llm.EmbeddingTier) bool {
	return engine == llm.EngineBundled && tier.Mode != llm.EmbedModeProvider
}

// runWithBundledEmbedder runs args with a validated bundled embedder live for the whole run: the
// live sidecar if there is one, else one it starts and stops afterwards, also on Ctrl-C or SIGTERM.
// The command gets ROBOTICUS_EMBEDDER_PORT, so it reaches that sidecar whatever port it is on. The
// embedder soak runs its tests this way instead of booting a daemon of its own. The command's exit
// status is this command's exit status.
func runWithBundledEmbedder(cmd *cobra.Command, cfg *core.Config, args []string) error {
	ctx, stopSignals := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	lease, err := daemon.EnsureBundledEmbedder(ctx, cfg)
	if err != nil {
		return fmt.Errorf("embedder FAIL: %w; run `roboticus models provision-embedder`", err)
	}
	_ = printBenchmarkField(os.Stderr, "Embedder", fmt.Sprintf("bundled sidecar on port %d, %s", lease.Port, embedderLeaseOrigin(lease)))

	child := exec.Command(args[0], args[1:]...)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	child.Env = append(os.Environ(), llm.EnvEmbedderPort+"="+strconv.Itoa(lease.Port))
	runErr := child.Run()
	lease.Release()
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		os.Exit(exitErr.ExitCode())
	}
	return runErr
}

func embedderLeaseOrigin(lease *daemon.EmbedderLease) string {
	if lease.Reused {
		return "already live, reused"
	}
	return "started for this run, then stopped"
}
