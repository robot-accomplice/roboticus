package models

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"roboticus/internal/modelstate"
)

const (
	benchmarkStatusPass     = "PASS"
	benchmarkStatusFail     = "FAIL"
	benchmarkStatusDegraded = "DEGRADED"

	benchmarkQualityBarWidth        = 10
	benchmarkModelColumnWidth       = 30
	benchmarkPromptPreviewRunes     = 180
	benchmarkPromptPreviewWidth     = 68
	benchmarkProgressPromptWidth    = 18
	benchmarkProgressStatusWidth    = 5
	benchmarkProgressOutcomeWidth   = 13
	benchmarkProgressQualityWidth   = 5
	benchmarkProgressGradeWidth     = 2
	benchmarkProgressLLMWidth       = 8
	benchmarkProgressRuntimeWidth   = 10
	benchmarkProgressTotalWidth     = 8
	benchmarkResponseSeparator      = ": "
	benchmarkMinResponseWidth       = 36
	benchmarkMaxResponseWidth       = 88
	benchmarkDefaultTerminalWidth   = 140
	benchmarkEllipsis               = "..."
	benchmarkFieldLabelWidth        = 14
	benchmarkPlanModelWidth         = 40
	benchmarkPlanRouteWidth         = 6
	benchmarkPlanRowsWidth          = 6
	benchmarkFieldIndent            = "    "
	benchmarkComparisonRankWidth    = 5
	benchmarkComparisonGradeWidth   = 5
	benchmarkComparisonEvidWidth    = 5
	benchmarkComparisonIntentWidth  = 5
	benchmarkComparisonAvgTimeWidth = 14
)

func exerciseConfigFingerprint(config map[string]any) string {
	b, err := json.Marshal(config)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func currentGitRevision() string {
	out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func startExerciseRun(ctx context.Context, store *db.Store, cfg core.Config, models []string, iterations int, config map[string]any, intentClass, promptFilter, warmupMode string) (string, error) {
	if store == nil {
		return "", fmt.Errorf("exercise store is required")
	}
	notes := ""
	if strings.TrimSpace(intentClass) != "" {
		notes = "intent filter: " + intentClass
	}
	if strings.TrimSpace(promptFilter) != "" {
		notes = strings.TrimSpace(fmt.Sprintf("%s prompt filter: %s", notes, promptFilter))
	}
	if strings.TrimSpace(warmupMode) != "" && warmupMode != string(llm.ExerciseWarmupAuto) {
		notes = strings.TrimSpace(fmt.Sprintf("%s warmup: %s", notes, warmupMode))
	}
	runID := db.NewID()
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{
		RunID:             runID,
		Initiator:         "cli",
		Status:            "running",
		ModelCount:        len(models),
		Models:            models,
		Iterations:        iterations,
		ConfigFingerprint: exerciseConfigFingerprint(config),
		GitRevision:       currentGitRevision(),
		Notes:             notes,
		StartResources:    snapshotPtr(hostresources.Sample(ctx)),
		StartModelStates:  modelstate.SampleMany(ctx, &cfg, models),
	}); err != nil {
		return "", err
	}
	return runID, nil
}

func appendExerciseRunResult(ctx context.Context, store *db.Store, runID string, o llm.PromptOutcome) error {
	if store == nil {
		return fmt.Errorf("exercise store is required")
	}
	errMsg := ""
	if o.Err != nil {
		errMsg = o.Err.Error()
	}
	artifactEvidence := ""
	if o.ArtifactEvidence != nil {
		if raw, err := json.Marshal(o.ArtifactEvidence); err == nil {
			artifactEvidence = string(raw)
		}
	}
	return db.InsertExerciseResult(ctx, store, db.ExerciseResultRow{
		ID:               db.NewID(),
		RunID:            runID,
		TurnID:           o.TurnID,
		Model:            o.Model,
		IntentClass:      o.Prompt.Intent.String(),
		Complexity:       o.Prompt.Complexity.String(),
		Prompt:           o.Prompt.Prompt,
		Content:          o.Content,
		Quality:          o.Quality,
		LatencyMs:        o.LatencyMs,
		PhaseTimings:     modelbench.MarshalExercisePhaseTimings(o.PhaseTimings),
		ArtifactEvidence: artifactEvidence,
		Passed:           o.Passed,
		ResultClass:      string(o.OutcomeClass),
		ErrorMsg:         errMsg,
		ResourceStart:    o.ResourceStart,
		ResourceEnd:      o.ResourceEnd,
		ModelStateStart:  o.ModelStateStart,
		ModelStateEnd:    o.ModelStateEnd,
	})
}

func completeExerciseRun(ctx context.Context, store *db.Store, cfg core.Config, runID, status, notes string, models []string) error {
	if store == nil {
		return fmt.Errorf("exercise store is required")
	}
	return db.CompleteBaselineRun(ctx, store, runID, status, notes, snapshotPtr(hostresources.Sample(ctx)), modelstate.SampleMany(ctx, &cfg, models))
}

func flushExerciseScorecard(ctx context.Context, store *db.Store) error {
	if store == nil {
		return fmt.Errorf("exercise store is required")
	}
	if _, err := store.ExecContext(ctx, `DELETE FROM exercise_results`); err != nil {
		return err
	}
	_, err := store.ExecContext(ctx, `DELETE FROM baseline_runs`)
	return err
}

func resetExerciseScorecard(ctx context.Context, store *db.Store, model string) (int64, error) {
	if store == nil {
		return 0, fmt.Errorf("exercise store is required")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		res, err := store.ExecContext(ctx, `DELETE FROM exercise_results`)
		if err != nil {
			return 0, err
		}
		cleared, _ := res.RowsAffected()
		if _, err := store.ExecContext(ctx, `DELETE FROM baseline_runs`); err != nil {
			return cleared, err
		}
		return cleared, nil
	}
	res, err := store.ExecContext(ctx, `DELETE FROM exercise_results WHERE model = ?`, model)
	if err != nil {
		return 0, err
	}
	cleared, _ := res.RowsAffected()
	_, err = store.ExecContext(ctx, `
DELETE FROM baseline_runs
WHERE NOT EXISTS (
	SELECT 1 FROM exercise_results e WHERE e.run_id = baseline_runs.run_id
)`)
	return cleared, err
}

func exerciseConfigMap(cfg core.Config) map[string]any {
	var out map[string]any
	b, err := json.Marshal(cfg)
	if err != nil {
		return map[string]any{}
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func snapshotPtr(s hostresources.Snapshot) *hostresources.Snapshot {
	return &s
}

func suppressBenchmarkFrameworkLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous != zerolog.Disabled {
		zerolog.SetGlobalLevel(zerolog.Disabled)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
}

func confirmBenchmarkQuiescedEnvironment(cmd *cobra.Command, assumeQuiesced bool) error {
	out := cmd.OutOrStdout()
	if err := printBenchmarkPreflight(out); err != nil {
		return fmt.Errorf("write benchmark quiescence warning: %w", err)
	}
	if assumeQuiesced || truthyEnv("ROBOTICUS_ASSUME_QUIESCED") {
		if err := printBenchmarkField(out, "Confirmation", "ROBOTICUS_ASSUME_QUIESCED/--assume-quiesced set; continuing without interactive confirmation."); err != nil {
			return fmt.Errorf("write benchmark quiescence warning: %w", err)
		}
		return nil
	}
	if !stdinIsTerminal() {
		return fmt.Errorf("interactive confirmation required before benchmarking; re-run from a terminal and answer yes, or pass --assume-quiesced / set ROBOTICUS_ASSUME_QUIESCED=1 only after intentionally quiescing the host")
	}
	if _, err := fmt.Fprint(out, "\n  Proceed with host quiesced? [y/N] "); err != nil {
		return fmt.Errorf("write benchmark quiescence prompt: %w", err)
	}
	reader := bufio.NewReader(cmd.InOrStdin())
	answer, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read benchmark confirmation: %w", err)
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer == "y" || answer == "yes" {
		return nil
	}
	return fmt.Errorf("benchmark aborted before exercising models")
}

func printBenchmarkPreflight(out io.Writer) error {
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if err := printBenchmarkSectionTitle(out, "Resource contention warning"); err != nil {
		return err
	}
	if err := printBenchmarkField(out, "Recommended", "quiesce agents/daemons, model servers, browser automation, indexing, builds, and CPU/GPU/disk-heavy jobs."); err != nil {
		return err
	}
	if err := printBenchmarkField(out, "Impact", "quality, latency, model-route attribution, and host telemetry are only meaningful on a quiet host."); err != nil {
		return err
	}
	return printBenchmarkField(out, "Local models", "contention can increase timeouts and materially lower measured quality.")
}

func printBenchmarkSectionTitle(out io.Writer, title string) error {
	_, err := fmt.Fprintln(out, benchmarkCLITheme().CLISectionLine("  ", title))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out)
	return err
}

func printBenchmarkField(out io.Writer, label, value string) error {
	_, err := fmt.Fprintln(out, benchmarkCLITheme().CLIFieldLine(benchmarkFieldIndent, label, value, benchmarkFieldLabelWidth))
	return err
}

func truthyEnv(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "y":
		return true
	default:
		return false
	}
}

func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

var modelsCmd = &cobra.Command{
	Use:   "models",
	Short: "Query available models and routing diagnostics",
}

var modelsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List model scorecards and routing strategy",
	RunE: func(cmd *cobra.Command, args []string) error {
		restoreLogLevel := suppressBenchmarkFrameworkLogs()
		defer restoreLogLevel()

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		rows, err := localModelComparisonRows(cmd.Context(), cfg)
		if err != nil {
			return err
		}
		rows = addConfiguredModelsToComparisonRows(rows, cfg)
		renderModelsListReport(cfg, rows)
		return nil
	},
}

var modelsDiagnosticsCmd = &cobra.Command{
	Use:   "diagnostics",
	Short: "Show model routing diagnostics",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		data := localRoutingDiagnostics(cmd.Context(), cfg)
		cmdutil.PrintJSON(data)
		return nil
	},
}

var modelsMediaBenchmarkCmd = &cobra.Command{
	Use:   "media-benchmark",
	Short: "Run fixture-backed media processing benchmarks",
	Long: `Run deterministic media processing benchmark families without touching
production state or requiring random live hardware. The command exercises the
runtime media services through fixture-backed adapters so STT, TTS, camera,
vision preprocessing, video frame extraction, and end-to-end media-turn
attribution are visible before live media drills.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		familyFlags, _ := cmd.Flags().GetStringSlice("family")
		families, err := modelbench.ParseMediaBenchmarkFamilies(familyFlags)
		if err != nil {
			return err
		}
		report, err := modelbench.RunFixtureMediaBenchmarks(cmd.Context(), families)
		if err != nil {
			return err
		}
		if viper.GetBool("json") {
			cmdutil.PrintJSON(report)
			return nil
		}
		return renderMediaBenchmarkReport(cmd.OutOrStdout(), report)
	},
}

func localRoutingDiagnostics(ctx context.Context, cfg core.Config) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	var store *db.Store
	if strings.TrimSpace(cfg.Database.Path) != "" {
		if opened, err := db.Open(cfg.Database.Path); err == nil {
			store = opened
			defer func() { _ = store.Close() }()
		}
	}
	specs := make([]string, 0, 1+len(cfg.Models.Fallback))
	if strings.TrimSpace(cfg.Models.Primary) != "" {
		specs = append(specs, cfg.Models.Primary)
	}
	specs = append(specs, cfg.Models.Fallback...)
	policies := llm.EffectiveModelPolicies(ctx, store, cfg.Models.Policy)
	overrides := make(map[string]llm.RoleEligibility, len(cfg.Models.RoleEligibility))
	for model, eligibility := range cfg.Models.RoleEligibility {
		overrides[model] = llm.RoleEligibility{
			Orchestrator: eligibility.Orchestrator,
			Subagent:     eligibility.Subagent,
			Reason:       eligibility.Reason,
		}
	}
	persistedPolicies := []db.ModelPolicyRow{}
	if store != nil {
		persistedPolicies = db.ListModelPolicies(ctx, store)
	}
	return map[string]any{
		"config": map[string]any{
			"routing_mode":      cfg.Models.Routing.Mode,
			"primary":           cfg.Models.Primary,
			"fallbacks":         cfg.Models.Fallback,
			"policy":            cfg.Models.Policy,
			"persisted_policy":  persistedPolicies,
			"cost_aware":        cfg.Models.Routing.CostAware,
			"cost_weight":       cfg.Models.Routing.CostWeight,
			"role_eligibility":  cfg.Models.RoleEligibility,
			"effective_policy":  llm.EffectiveModelPolicy(specs, policies),
			"effective_targets": llm.EffectiveRoleEligibility(specs, overrides),
		},
	}
}

var modelsScanCmd = &cobra.Command{
	Use:   "scan [provider]",
	Short: "Scan providers for available models",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		directResults := map[string][]string{}

		providers := providerURLsFromCore(cfg)
		for name, url := range providers {
			if len(args) > 0 && !strings.EqualFold(name, args[0]) {
				continue
			}
			models := probeProvider(name, url)
			if len(models) > 0 {
				directResults[name] = models
			}
		}

		if len(directResults) > 0 {
			var allDiscovered []string
			var rows [][]string
			providerNames := make([]string, 0, len(directResults))
			for provider := range directResults {
				providerNames = append(providerNames, provider)
			}
			sort.Strings(providerNames)
			for _, provider := range providerNames {
				models := directResults[provider]
				sort.Strings(models)
				for _, m := range models {
					allDiscovered = append(allDiscovered, provider+"/"+m)
					rows = append(rows, []string{provider, m})
				}
			}
			_ = printBenchmarkSectionTitle(os.Stdout, "Discovered models")
			cmdutil.OutputTable([]string{"Provider", "Model"}, rows)
			fmt.Println()

			// Offer to add to config.
			fmt.Print("  Add discovered models to your config? [y/N] ")
			var input string
			if _, err := fmt.Scanln(&input); err != nil && err.Error() != "unexpected newline" {
				fmt.Fprintf(os.Stderr, "  (stdin read error: %v)\n", err)
			}
			if strings.ToLower(input) == "y" || strings.ToLower(input) == "yes" {
				// Set the first as primary, rest as fallbacks.
				if len(allDiscovered) > 0 {
					if _, err := applyModelChainConfig(cmd.Context(), cfg, allDiscovered[0], allDiscovered[1:]); err != nil {
						_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("update failed: %v", err))
					} else {
						_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("primary=%s, %d fallback(s)", allDiscovered[0], len(allDiscovered)-1))
					}
				}
			} else {
				fmt.Print("  Print TOML snippet instead? [Y/n] ")
				if _, err := fmt.Scanln(&input); err != nil && err.Error() != "unexpected newline" {
					fmt.Fprintf(os.Stderr, "  (stdin read error: %v)\n", err)
				}
				if input == "" || strings.ToLower(input) == "y" || strings.ToLower(input) == "yes" {
					fmt.Println("  [models]")
					if len(allDiscovered) > 0 {
						fmt.Printf("  primary = %q\n", allDiscovered[0])
					}
					if len(allDiscovered) > 1 {
						var fbs []string
						for _, m := range allDiscovered[1:] {
							fbs = append(fbs, fmt.Sprintf("%q", m))
						}
						fmt.Printf("  fallbacks = [%s]\n", strings.Join(fbs, ", "))
					}
					fmt.Println()
				}
			}
			return nil
		}

		fmt.Println("No models discovered from locally configured providers.")
		return nil
	},
}

func providerURLsFromCore(cfg core.Config) map[string]string {
	result := map[string]string{}
	for name, provider := range cfg.Providers {
		if strings.TrimSpace(provider.URL) == "" {
			continue
		}
		result[name] = strings.TrimRight(provider.URL, "/")
	}
	return result
}

func applyModelChainConfig(ctx context.Context, cfg core.Config, primary string, fallbacks []string) (string, error) {
	var store *db.Store
	if strings.TrimSpace(cfg.Database.Path) != "" {
		if opened, err := db.Open(cfg.Database.Path); err == nil {
			store = opened
			defer func() { _ = store.Close() }()
		}
	}
	return core.ApplyConfigPatch(ctx, store, map[string]any{
		"models": map[string]any{
			"primary":   primary,
			"fallbacks": fallbacks,
		},
	})
}

// probeProvider attempts to discover models by hitting the provider's model endpoint directly.
func probeProvider(name, baseURL string) []string {
	client := &http.Client{Timeout: 5 * time.Second}

	// Try Ollama-style endpoint first.
	if models := probeOllama(client, baseURL); len(models) > 0 {
		return models
	}

	// Try OpenAI-compatible endpoint.
	if models := probeOpenAI(client, baseURL); len(models) > 0 {
		return models
	}

	return nil
}

func probeOllama(client *http.Client, baseURL string) []string {
	resp, err := client.Get(baseURL + "/api/tags")
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	var data map[string]any
	if json.Unmarshal(body, &data) != nil {
		return nil
	}
	models, ok := data["models"].([]any)
	if !ok {
		return nil
	}
	var result []string
	for _, m := range models {
		mm, _ := m.(map[string]any)
		if name, ok := mm["name"].(string); ok {
			result = append(result, name)
		} else if name, ok := mm["model"].(string); ok {
			result = append(result, name)
		}
	}
	return result
}

func probeOpenAI(client *http.Client, baseURL string) []string {
	resp, err := client.Get(baseURL + "/v1/models")
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	var data map[string]any
	if json.Unmarshal(body, &data) != nil {
		return nil
	}
	models, ok := data["data"].([]any)
	if !ok {
		return nil
	}
	var result []string
	for _, m := range models {
		mm, _ := m.(map[string]any)
		if id, ok := mm["id"].(string); ok {
			result = append(result, id)
		}
	}
	return result
}

// modelsExerciseCmd is the single consolidated exercise command,
// replacing the formerly separate `exercise` (single-model) and
// `baseline` (all-models) commands. They did the same thing — exercise
// models through the prompt matrix, score, aggregate — just differing
// in selector and output shape. The consolidation makes the CLI a thin
// connector around internal/llm.ExerciseModels.
var modelsExerciseCmd = &cobra.Command{
	Use:   "exercise [model...]",
	Short: "Exercise models through the prompt matrix to establish quality baselines",
	Long: `Exercise runs models through the 35-prompt matrix across 7 intent classes
(Execution, Delegation, Introspection, Conversation, Memory Recall, Tool Use,
Coding) and produces per-intent quality + latency scorecards. The cross-model
comparison table is ALWAYS shown — absolute scores are meaningless without
peer context. Exercised models are highlighted with a star (★) so operators
can see their fresh run in the context of the full baselined landscape.

SELECTOR:
  No args     → exercise every configured model (primary + fallbacks)
  One or more → exercise just those models (useful for re-baselining a
                specific one without touching the others)

FLAGS:
  -n N             Run the matrix N times per model for statistical
                   confidence. Default: 1.
  --intent NAME    Exercise only one canonical intent slice from the
                   matrix (for example TOOL_USE or MEMORY_RECALL).
  --prompt ROW     Exercise one exact canonical prompt row, e.g. TOOL_USE:C2.
  --warmup MODE    Warm-up policy: auto, skip, or force. Auto preserves
                   current baseline behavior; skip is useful for focused
                   scoring/classification diagnosis on local models.
  --assume-quiesced
                   Skip the interactive resource-contention confirmation
                   after printing the host-quiescence recommendation. Use
                   only after intentionally quiescing agents/local models.
  --new-only       Resume missing benchmark rows only. Completed canonical
                   rows are skipped; partially completed models continue.
                   Only applies when no model args are given.
  --flush          Flush all existing quality observations before
                   exercising. Preserves the old ` + "`baseline`" + ` command's
                   re-baseline-from-scratch semantics.
  --min-quality N  Flag models scoring below this threshold (0.0–1.0)
                   in the final output. Useful for CI gating.

The process begins with a warm-up stage for local models (two trivial
calls: cold + warm-transition) so cold-start cost doesn't pollute the
scored latency averages. Cloud models skip warm-up.`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		iterations, _ := cmd.Flags().GetInt("iterations")
		if iterations < 1 {
			iterations = 1
		}
		minQuality, _ := cmd.Flags().GetFloat64("min-quality")
		newOnly, _ := cmd.Flags().GetBool("new-only")
		flush, _ := cmd.Flags().GetBool("flush")
		intentName, _ := cmd.Flags().GetString("intent")
		promptFilter, _ := cmd.Flags().GetString("prompt")
		warmupModeRaw, _ := cmd.Flags().GetString("warmup")
		warmupMode := llm.ExerciseWarmupMode(strings.ToLower(strings.TrimSpace(warmupModeRaw)))
		if warmupMode == "" {
			warmupMode = llm.ExerciseWarmupAuto
		}
		if warmupMode != llm.ExerciseWarmupAuto && warmupMode != llm.ExerciseWarmupSkip && warmupMode != llm.ExerciseWarmupForce {
			return fmt.Errorf("invalid warmup mode %q (want auto, skip, or force)", warmupModeRaw)
		}
		var intentFilter *llm.IntentClass
		intentLabel := ""
		if strings.TrimSpace(intentName) != "" {
			intent, err := llm.ParseIntentClassStrict(intentName)
			if err != nil {
				return err
			}
			intentFilter = &intent
			intentLabel = intent.String()
		}
		promptFilter = strings.ToUpper(strings.TrimSpace(promptFilter))
		if promptFilter != "" {
			rowIntent, _, err := llm.ParseExerciseRowSelector(promptFilter)
			if err != nil {
				return err
			}
			if intentFilter != nil && rowIntent != *intentFilter {
				return fmt.Errorf("prompt row %s conflicts with intent filter %s", promptFilter, intentLabel)
			}
		}
		assumeQuiesced, _ := cmd.Flags().GetBool("assume-quiesced")
		if err := confirmBenchmarkQuiescedEnvironment(cmd, assumeQuiesced); err != nil {
			return err
		}

		restoreLogLevel := suppressBenchmarkFrameworkLogs()
		defer restoreLogLevel()

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		config := exerciseConfigMap(cfg)
		exerciseCfg := &cfg
		store, err := db.Open(cfg.Database.Path)
		if err != nil {
			return fmt.Errorf("open exercise store: %w", err)
		}
		defer func() { _ = store.Close() }()

		plans, err := resolveExercisePlan(cmd.Context(), cfg, store, args, newOnly, intentFilter, promptFilter)
		if err != nil {
			return err
		}
		models := exercisePlanModels(plans)
		if len(models) == 0 {
			fmt.Println("  No models to exercise.")
			return nil
		}

		totalPromptRows := exercisePlanPromptRows(plans)
		totalScoredCalls := totalPromptRows * iterations
		printExercisePlanSummary(os.Stdout, exercisePlanSummary{
			Config:           exerciseCfg,
			Plans:            plans,
			ModelCount:       len(models),
			TotalPromptRows:  totalPromptRows,
			Iterations:       iterations,
			TotalScoredCalls: totalScoredCalls,
			IntentLabel:      intentLabel,
			PromptFilter:     promptFilter,
			WarmupMode:       warmupMode,
			Flush:            flush,
			AllModels:        len(args) == 0,
			MinimumQuality:   minQuality,
		})

		// Optional score flush before exercising (preserves the old
		// `baseline` command's reset-first semantic).
		if flush {
			if err := flushExerciseScorecard(cmd.Context(), store); err != nil {
				_ = printBenchmarkField(os.Stdout, "Flush", fmt.Sprintf("failed: %v (continuing anyway)", err))
			} else {
				_ = printBenchmarkField(os.Stdout, "Flush", "all quality scores flushed")
			}
		}
		scorecardBefore := db.ExerciseScorecard(cmd.Context(), store)

		// Dispatch to the business-logic orchestrator.
		runID, err := startExerciseRun(cmd.Context(), store, cfg, models, iterations, config, intentLabel, promptFilter, string(warmupMode))
		if err != nil {
			return fmt.Errorf("start exercise run: %w", err)
		}
		runStatus := "completed"
		runNotes := ""
		runtime, err := daemon.NewBenchmarkRuntime(cmd.Context(), &cfg, store)
		if err != nil {
			runStatus = "failed"
			runNotes = err.Error()
			return err
		}
		defer runtime.Close()
		defer func() {
			if err := completeExerciseRun(context.Background(), store, cfg, runID, runStatus, runNotes, models); err != nil {
				fmt.Fprintf(os.Stderr, "  warning: failed to finalize exercise run %s: %v\n", runID, err)
			}
		}()

		var persistErr error
		report := llm.ExerciseReport{}
		unreachableLocalProviders := make(map[string]struct{})
		for _, plan := range plans {
			req := llm.ExerciseRequest{
				Models:        []string{plan.Model},
				PromptFilters: plan.PromptFilters,
				Iterations:    iterations,
				SendPrompt:    modelbench.PipelinePromptSender(runtime.Pipeline, store, cfg.Agent.Name),
				SendWarmup:    modelbench.PipelineWarmupSender(runtime.Pipeline, store, cfg.Agent.Name),
				OnPromptHeader: func(totalPrompts int) {
					renderPromptProgressHeader(totalPrompts)
				},
				OnPrompt: func(o llm.PromptOutcome) {
					renderPromptProgress(o)
					if persistErr != nil {
						return
					}
					if err := appendExerciseRunResult(cmd.Context(), store, runID, o); err != nil {
						persistErr = err
					}
				},
				Progress: os.Stdout,
				SampleModelState: func(ctx context.Context, model string) *modelstate.Snapshot {
					snapshot := modelstate.Sample(ctx, exerciseCfg, model)
					if snapshot.Empty() {
						return nil
					}
					return &snapshot
				},
				WarmupMode:                warmupMode,
				IsLocal:                   func(m string) bool { return llm.ExerciseModelIsLocal(exerciseCfg, m) },
				ModelTimeout:              func(m string) time.Duration { return llm.ExerciseModelTimeout(exerciseCfg, m) },
				UnreachableLocalProviders: unreachableLocalProviders,
			}
			partial, err := llm.ExerciseModels(cmd.Context(), req)
			if err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					runStatus = "canceled"
				} else {
					runStatus = "failed"
				}
				runNotes = err.Error()
				return fmt.Errorf("exercise: %w", err)
			}
			report.Models = append(report.Models, partial.Models...)
		}
		if persistErr != nil {
			runStatus = "failed"
			runNotes = persistErr.Error()
			return fmt.Errorf("persist exercise results: %w", persistErr)
		}

		// Always render the cross-model comparison — a single model's
		// 0.71 is uninterpretable without peer context. Exercised
		// models get the ★ highlight.
		renderExerciseReport(report, db.ExerciseScorecard(cmd.Context(), store), scorecardBefore, minQuality)
		return nil
	},
}

type exerciseModelPlan struct {
	Model         string
	PromptFilters []string
}

type exercisePlanSummary struct {
	Config           *core.Config
	Plans            []exerciseModelPlan
	ModelCount       int
	TotalPromptRows  int
	Iterations       int
	TotalScoredCalls int
	IntentLabel      string
	PromptFilter     string
	WarmupMode       llm.ExerciseWarmupMode
	Flush            bool
	AllModels        bool
	MinimumQuality   float64
}

func printExercisePlanSummary(out io.Writer, summary exercisePlanSummary) {
	_, _ = fmt.Fprintln(out)
	_ = printBenchmarkSectionTitle(out, "Exercise plan")
	_ = printBenchmarkField(out, "Models", fmt.Sprintf("%d", summary.ModelCount))
	_ = printBenchmarkField(out, "Calls", fmt.Sprintf("%d prompt rows × %d iteration(s) = %d scored calls", summary.TotalPromptRows, summary.Iterations, summary.TotalScoredCalls))
	_ = printBenchmarkField(out, "Timeouts", formatExerciseTimeoutScale())
	if strings.TrimSpace(summary.IntentLabel) != "" {
		_ = printBenchmarkField(out, "Intent filter", summary.IntentLabel)
	}
	if strings.TrimSpace(summary.PromptFilter) != "" {
		_ = printBenchmarkField(out, "Prompt filter", summary.PromptFilter)
	}
	if summary.WarmupMode != "" && summary.WarmupMode != llm.ExerciseWarmupAuto {
		_ = printBenchmarkField(out, "Warm-up mode", string(summary.WarmupMode))
	}
	if summary.Flush && summary.AllModels {
		_ = printBenchmarkField(out, "Flush", "quality scores will be flushed before exercising")
	}
	if summary.MinimumQuality > 0 {
		_ = printBenchmarkField(out, "Min quality", fmt.Sprintf("%.0f%%; models below this will be flagged", summary.MinimumQuality*100))
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, formatExerciseModelPlanHeader())
	_, _ = fmt.Fprintln(out, formatExerciseModelPlanSeparator())
	for _, plan := range summary.Plans {
		_, _ = fmt.Fprintln(out, formatExerciseModelPlanLine(summary.Config, plan))
	}
	_, _ = fmt.Fprintln(out)
}

func renderMediaBenchmarkReport(out io.Writer, report *modelbench.MediaBenchmarkReport) error {
	if report == nil {
		return fmt.Errorf("media benchmark report is required")
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if err := printBenchmarkSectionTitle(out, "Media benchmark"); err != nil {
		return err
	}
	rows := make([][]string, 0, len(report.Results))
	for _, result := range report.Results {
		state := benchmarkStatusPass
		if result.State != modelbench.MediaBenchmarkStatePass {
			state = benchmarkStatusFail
		}
		rows = append(rows, []string{
			string(result.Family),
			state,
			result.FailureClass,
			fmt.Sprintf("%.2f", result.Quality),
			result.Grade,
			fmt.Sprintf("%dms", result.MediaServiceLatencyMs),
			formatOptionalMillis(result.LLMLatencyMs),
			fmt.Sprintf("%dms", result.TotalLatencyMs),
			mediaBenchmarkEvidenceSummary(result),
		})
	}
	_, err := fmt.Fprintln(out, benchmarkCLITheme().CLITable("    ", []core.CLITableColumn{
		{Header: "FAMILY"},
		{Header: "STATE"},
		{Header: "DETAIL"},
		{Header: "Q", Align: core.CLIAlignRight},
		{Header: "G", Align: core.CLIAlignRight},
		{Header: "MEDIA", Align: core.CLIAlignRight},
		{Header: "LLM", Align: core.CLIAlignRight},
		{Header: "TOTAL", Align: core.CLIAlignRight},
		{Header: "EVIDENCE"},
	}, rows))
	return err
}

func formatOptionalMillis(value int64) string {
	if value <= 0 {
		return "-"
	}
	return fmt.Sprintf("%dms", value)
}

func mediaBenchmarkEvidenceSummary(result modelbench.MediaBenchmarkResult) string {
	switch result.Family {
	case modelbench.MediaBenchmarkSTT:
		return strings.TrimSpace(result.Transcript)
	case modelbench.MediaBenchmarkTTS:
		return fmt.Sprintf("%s %d bytes", result.VoiceID, result.AudioBytes)
	case modelbench.MediaBenchmarkCamera:
		return strings.TrimSpace(fmt.Sprintf("%s %s %d bytes", result.DeviceID, result.MediaType, result.SizeBytes))
	case modelbench.MediaBenchmarkVideo:
		return fmt.Sprintf("%d frame(s), %d bytes", result.FrameCount, result.SizeBytes)
	case modelbench.MediaBenchmarkVisionPreprocess:
		return strings.TrimSpace(result.Route + " " + result.Description)
	case modelbench.MediaBenchmarkEndToEndMediaTurn:
		return strings.TrimSpace(result.Route + " " + result.Description)
	default:
		return result.Detail
	}
}

func formatExerciseModelPlanHeader() string {
	header := fmt.Sprintf(
		"%-*s  %-*s  %*s  %s",
		benchmarkPlanModelWidth,
		"MODEL",
		benchmarkPlanRouteWidth,
		"ROUTE",
		benchmarkPlanRowsWidth,
		"ROWS",
		"BASE TIMEOUT",
	)
	return fmt.Sprintf(
		"%s%s",
		benchmarkFieldIndent,
		benchmarkCLITheme().CLIMuted(header),
	)
}

func formatExerciseModelPlanSeparator() string {
	header := formatExerciseModelPlanHeader()
	return benchmarkFieldIndent + benchmarkCLITheme().CLIRule(visibleStringWidth(strings.TrimPrefix(header, benchmarkFieldIndent)))
}

func formatExerciseModelPlanLine(cfg *core.Config, plan exerciseModelPlan) string {
	label := "local"
	if !llm.ExerciseModelIsLocal(cfg, plan.Model) {
		label = "cloud"
	}
	return fmt.Sprintf(
		"%s%-*s  %-*s  %*d  %s",
		benchmarkFieldIndent,
		benchmarkPlanModelWidth,
		truncateBenchmarkField(plan.Model, benchmarkPlanModelWidth),
		benchmarkPlanRouteWidth,
		label,
		benchmarkPlanRowsWidth,
		len(plan.PromptFilters),
		llm.ExerciseModelTimeout(cfg, plan.Model),
	)
}

func formatExerciseTimeoutScale() string {
	return "C0/C1 base; C2 1.5×; C3 2×; C4 2.5×; cold warm-up 2×; warm-transition base"
}

// resolveExerciseModelList is retained for tests and legacy call sites that
// only need the model names. New benchmark execution should use
// resolveExercisePlan so partial baselines can resume at row granularity.
func resolveExerciseModelList(ctx context.Context, cfg core.Config, store *db.Store, args []string, newOnly bool) ([]string, error) {
	plans, err := resolveExercisePlan(ctx, cfg, store, args, newOnly, nil, "")
	if err != nil {
		return nil, err
	}
	return exercisePlanModels(plans), nil
}

// resolveExercisePlan turns the CLI args + flags into the final resumable
// model/prompt-row execution plan. Rules:
//   - Explicit args → use those verbatim.
//   - No args → enumerate every configured model (primary + fallbacks).
//   - --new-only only applies when no args are given (explicit args
//     are the operator's expressed intent; --new-only filtering
//     against them would be surprising).
func resolveExercisePlan(ctx context.Context, cfg core.Config, store *db.Store, args []string, newOnly bool, intentFilter *llm.IntentClass, promptFilter string) ([]exerciseModelPlan, error) {
	selectors, err := selectedExercisePromptSelectors(intentFilter, promptFilter)
	if err != nil {
		return nil, err
	}
	if len(args) > 0 {
		return exercisePlansForModels(args, selectors), nil
	}

	var configured []string
	if strings.TrimSpace(cfg.Models.Primary) != "" {
		configured = append(configured, cfg.Models.Primary)
	}
	for _, fallback := range cfg.Models.Fallback {
		if strings.TrimSpace(fallback) != "" {
			configured = append(configured, fallback)
		}
	}

	if !newOnly {
		return exercisePlansForModels(configured, selectors), nil
	}

	coverage := exercisePromptAttemptCoverageByModel(ctx, store)
	plans := make([]exerciseModelPlan, 0, len(configured))
	for _, m := range configured {
		covered := coveredPromptSelectors(coverage, m)
		missing := missingExerciseSelectors(selectors, covered)
		switch {
		case len(missing) == 0:
			_ = printBenchmarkField(os.Stdout, "Skipping", fmt.Sprintf("%s (%d/%d prompt rows already attempted)", m, len(selectors), len(selectors)))
			continue
		case len(missing) < len(selectors):
			_ = printBenchmarkField(os.Stdout, "Resuming", fmt.Sprintf("%s (%d/%d prompt rows already attempted; %d remaining)", m, len(selectors)-len(missing), len(selectors), len(missing)))
		}
		plans = append(plans, exerciseModelPlan{Model: m, PromptFilters: missing})
	}
	return plans, nil
}

func selectedExercisePromptSelectors(intentFilter *llm.IntentClass, promptFilter string) ([]string, error) {
	if strings.TrimSpace(promptFilter) != "" {
		intent, complexity, err := llm.ParseExerciseRowSelector(promptFilter)
		if err != nil {
			return nil, err
		}
		return []string{exercisePromptSelector(intent, complexity)}, nil
	}
	selectors := make([]string, 0, len(llm.ExerciseMatrix))
	for _, prompt := range llm.ExerciseMatrix {
		if intentFilter != nil && prompt.Intent != *intentFilter {
			continue
		}
		selectors = append(selectors, exercisePromptSelector(prompt.Intent, prompt.Complexity))
	}
	return selectors, nil
}

func exercisePlansForModels(models []string, selectors []string) []exerciseModelPlan {
	plans := make([]exerciseModelPlan, 0, len(models))
	for _, model := range models {
		plans = append(plans, exerciseModelPlan{
			Model:         model,
			PromptFilters: append([]string(nil), selectors...),
		})
	}
	return plans
}

func exercisePlanModels(plans []exerciseModelPlan) []string {
	models := make([]string, 0, len(plans))
	for _, plan := range plans {
		models = append(models, plan.Model)
	}
	return models
}

func exercisePlanPromptRows(plans []exerciseModelPlan) int {
	total := 0
	for _, plan := range plans {
		total += len(plan.PromptFilters)
	}
	return total
}

func exercisePromptAttemptCoverageByModel(ctx context.Context, store *db.Store) map[string]map[string]bool {
	canonicalRows := make(map[string]string, len(llm.ExerciseMatrix))
	for _, prompt := range llm.ExerciseMatrix {
		key := exercisePromptCoverageKey(prompt.Intent.String(), prompt.Complexity.String(), prompt.Prompt)
		canonicalRows[key] = exercisePromptSelector(prompt.Intent, prompt.Complexity)
	}
	coverage := make(map[string]map[string]bool)
	for _, row := range db.ExerciseAttemptedPromptRows(ctx, store) {
		selector, ok := canonicalRows[exercisePromptCoverageKey(row.IntentClass, row.Complexity, row.Prompt)]
		if !ok {
			continue
		}
		if coverage[row.Model] == nil {
			coverage[row.Model] = make(map[string]bool)
		}
		coverage[row.Model][selector] = true
	}
	return coverage
}

func exercisePromptCoverageKey(intentClass, complexity, prompt string) string {
	return strings.ToUpper(strings.TrimSpace(intentClass)) + "\x00" +
		strings.ToLower(strings.TrimSpace(complexity)) + "\x00" +
		strings.TrimSpace(prompt)
}

func coveredPromptSelectors(coverage map[string]map[string]bool, model string) map[string]bool {
	out := make(map[string]bool)
	for selector := range coverage[model] {
		out[selector] = true
	}
	bare := model
	if idx := strings.Index(model, "/"); idx >= 0 {
		bare = model[idx+1:]
	}
	for selector := range coverage[bare] {
		out[selector] = true
	}
	return out
}

func missingExerciseSelectors(selectors []string, covered map[string]bool) []string {
	missing := make([]string, 0, len(selectors))
	for _, selector := range selectors {
		if !covered[selector] {
			missing = append(missing, selector)
		}
	}
	return missing
}

func exercisePromptSelector(intent llm.IntentClass, complexity llm.ComplexityLevel) string {
	return fmt.Sprintf("%s:C%d", intent.String(), complexity)
}

// renderPromptPrefix is the OnBeforePromptFn callback. Prints the
// "[N/M] INTENT:Cx ... " prefix line (no newline) and starts a
// renderPromptProgress is the OnPromptFn callback that streams a
// result trailer (PASS/FAIL + quality + latency) onto the prefix
// line the orchestrator already printed. The orchestrator emits
// "[N/M] INTENT:Cx ... " with a spinner before the call; this
// callback closes out that line with the result and a newline.
//
// Per the v1.0.6 "no silent blocking calls" rule: prefix + spinner
// are emitted from inside the business logic (ExerciseModels uses
// core.RunWithSpinner) so every code path gets the same feedback
// uniformly — not just the CLI path.
func renderPromptProgress(o llm.PromptOutcome) {
	latency := formatPromptLatency(o)
	switch {
	case o.Err != nil:
		printPromptProgressWithResponse(
			o.PromptPrefixWidth,
			formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(o.OutcomeClass), nil, latency),
			formatExerciseFailureDetail(o),
			"",
		)
	case !o.Passed && strings.TrimSpace(o.Content) == "":
		printPromptProgressWithResponse(
			o.PromptPrefixWidth,
			formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(o.OutcomeClass), nil, latency),
			"",
			formatModelStateSummary(o.ModelStateEnd),
		)
	case !o.Passed:
		preview := formatExercisePreview(o.Content, benchmarkPromptPreviewRunes)
		printPromptProgressWithResponse(
			o.PromptPrefixWidth,
			formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(o.OutcomeClass), &o.Quality, latency),
			preview,
			formatModelStateSummary(o.ModelStateEnd),
		)
	default:
		preview := formatExercisePreview(o.Content, benchmarkPromptPreviewRunes)
		outcome := formatOutcomeClass(o.OutcomeClass)
		switch o.OutcomeClass {
		case llm.ExerciseOutcomeCleanPass:
			outcome = ""
		case llm.ExerciseOutcomeSlowPass:
			outcome = "slow"
		}
		printPromptProgressWithResponse(
			o.PromptPrefixWidth,
			formatPromptProgressPrefix(benchmarkStatusPass, outcome, &o.Quality, latency),
			preview,
			"",
		)
	}
}

func renderPromptProgressHeader(totalPrompts int) {
	theme := benchmarkCLITheme()
	indexWidth := benchmarkProgressIndexWidth(totalPrompts)
	header := fmt.Sprintf(
		"%s%-*s  %-*s  %-*s  %-*s  %*s  %*s  %*s  %*s  %*s  %s",
		benchmarkFieldIndent,
		indexWidth,
		"ROW",
		benchmarkProgressPromptWidth,
		"PROMPT",
		benchmarkProgressStatusWidth,
		"STATE",
		benchmarkProgressOutcomeWidth,
		"DETAIL",
		benchmarkProgressQualityWidth,
		"Q",
		benchmarkProgressGradeWidth,
		"G",
		benchmarkProgressLLMWidth,
		"LLM",
		benchmarkProgressRuntimeWidth,
		"ROBOTICUS",
		benchmarkProgressTotalWidth,
		"TOTAL",
		"RESPONSE",
	)
	fmt.Println(theme.CLIMuted(header))
	fmt.Println(benchmarkFieldIndent + theme.CLIRule(visibleStringWidth(strings.TrimPrefix(header, benchmarkFieldIndent))))
}

func benchmarkProgressIndexWidth(totalPrompts int) int {
	totalDigits := len(fmt.Sprintf("%d", totalPrompts))
	if totalDigits < 2 {
		totalDigits = 2
	}
	return (2 * totalDigits) + 3
}

func exerciseStatus(status string) string {
	theme := benchmarkCLITheme()
	padded := fmt.Sprintf("%-*s", benchmarkProgressStatusWidth, status)
	switch status {
	case benchmarkStatusPass:
		return theme.CLISuccess(padded)
	case benchmarkStatusFail:
		return theme.CLIError(padded)
	default:
		return padded
	}
}

func formatPromptProgressPrefix(status, outcome string, quality *float64, latency promptLatencyColumns) string {
	outcome = strings.TrimSpace(outcome)
	if outcome != "" {
		outcome = formatOutcomeClass(llm.ExerciseOutcomeClass(outcome))
	}
	outcome = truncateBenchmarkField(outcome, benchmarkProgressOutcomeWidth)
	if strings.TrimSpace(outcome) == "" && status != benchmarkStatusPass {
		outcome = "failure"
	}
	qualityLabel := "--"
	gradeLabel := fmt.Sprintf("%*s", benchmarkProgressGradeWidth, "--")
	if quality != nil {
		qualityLabel = fmt.Sprintf("%.2f", *quality)
		gradeLabel = formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(*quality))
	}
	return fmt.Sprintf(
		"%s  %-*s  %*s  %*s  %*s  %*s  %*s",
		exerciseStatus(status),
		benchmarkProgressOutcomeWidth,
		outcome,
		benchmarkProgressQualityWidth,
		qualityLabel,
		benchmarkProgressGradeWidth,
		gradeLabel,
		benchmarkProgressLLMWidth,
		latency.LLM,
		benchmarkProgressRuntimeWidth,
		latency.Roboticus,
		benchmarkProgressTotalWidth,
		latency.Total,
	)
}

func benchmarkCLITheme() *core.Theme {
	return core.ResolveTheme(
		core.ParseColorMode(viper.GetString("color")),
		core.ParseThemeVariant(viper.GetString("theme")),
	)
}

func printPromptProgressWithResponse(rowPrefixWidth int, prefix, preview, suffix string) {
	response := strings.TrimSpace(preview)
	suffix = strings.TrimSpace(suffix)
	if suffix != "" {
		if response != "" {
			response += " "
		}
		response += suffix
	}
	lines := wrapExerciseField(response, benchmarkResponseWidth(rowPrefixWidth, prefix))
	if len(lines) == 0 {
		fmt.Printf("%s\n", prefix)
		return
	}
	fmt.Printf("%s%s%s\n", prefix, benchmarkResponseSeparator, lines[0])
	continuationPrefix := strings.Repeat(" ", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	for _, line := range lines[1:] {
		fmt.Printf("%s%s\n", continuationPrefix, line)
	}
}

func benchmarkResponseWidth(rowPrefixWidth int, prefix string) int {
	columns := benchmarkTerminalColumns()
	width := columns - rowPrefixWidth - visibleStringWidth(prefix) - len(benchmarkResponseSeparator)
	if width < benchmarkMinResponseWidth {
		return benchmarkMinResponseWidth
	}
	if width > benchmarkMaxResponseWidth {
		return benchmarkMaxResponseWidth
	}
	return width
}

func benchmarkTerminalColumns() int {
	raw := strings.TrimSpace(os.Getenv("COLUMNS"))
	if raw == "" {
		return benchmarkDefaultTerminalWidth
	}
	columns, err := strconv.Atoi(raw)
	if err != nil || columns <= 0 {
		return benchmarkDefaultTerminalWidth
	}
	return columns
}

func visibleStringWidth(content string) int {
	return core.CLIVisibleWidth(content)
}

func formatExerciseFailureDetail(o llm.PromptOutcome) string {
	switch o.OutcomeClass {
	case llm.ExerciseOutcomeProviderTimeout:
		if o.PromptTimeoutMs > 0 {
			return "timeout after " + formatDurationMs(o.PromptTimeoutMs)
		}
		return "model call exceeded configured per-call timeout"
	case llm.ExerciseOutcomeProviderUnreachable:
		if summary := strings.TrimSpace(formatModelStateSummary(o.ModelStateEnd)); summary != "" {
			return summary
		}
		return "provider reachability failed"
	case llm.ExerciseOutcomeCreditExhausted:
		if o.Err != nil {
			return formatExercisePreview(o.Err.Error(), 160)
		}
		return "provider quota or credit exhausted"
	case llm.ExerciseOutcomeProviderSelection:
		if summary := strings.TrimSpace(formatModelStateSummary(o.ModelStateEnd)); summary != "" {
			return "no eligible measured target before provider call" + summary
		}
		return "no eligible measured target before provider call; check model policy or provider configuration"
	case llm.ExerciseOutcomeInvalidRequest,
		llm.ExerciseOutcomeProviderServerError,
		llm.ExerciseOutcomeModelUnavailable,
		llm.ExerciseOutcomeRunnerFailure,
		llm.ExerciseOutcomeTransportError:
		if o.Err != nil {
			return formatExercisePreview(compactBenchmarkError(o.Err.Error()), 260)
		}
	}
	if o.Err != nil {
		return formatExercisePreview(compactBenchmarkError(o.Err.Error()), 120)
	}
	return ""
}

func compactBenchmarkError(raw string) string {
	return llm.CompactProviderError(raw)
}

func formatDurationMs(ms int64) string {
	if ms <= 0 {
		return "0s"
	}
	return (time.Duration(ms) * time.Millisecond).String()
}

func formatExercisePreview(content string, maxRunes int) string {
	preview := strings.TrimSpace(stripANSIEscapeSequences(content))
	if preview == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range preview {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r == '`':
			b.WriteByte('\'')
		case unicode.IsControl(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	role, body := splitBenchmarkPreviewRole(strings.Join(strings.Fields(b.String()), " "))
	preview = body
	if preview == "" || maxRunes <= 0 {
		return formatBenchmarkPreviewRole(role) + preview
	}
	count := 0
	for idx := range preview {
		if count == maxRunes {
			return formatBenchmarkPreviewRole(role) + strings.TrimSpace(preview[:idx]) + benchmarkEllipsis
		}
		count++
	}
	return formatBenchmarkPreviewRole(role) + preview
}

func splitBenchmarkPreviewRole(content string) (string, string) {
	content = strings.TrimSpace(content)
	for _, role := range []string{"assistant", "user", "system", "tool"} {
		for _, token := range []string{
			"<|" + role + "|>",
			"<" + role + ">",
			role + ":",
			strings.ToUpper(role) + ":",
		} {
			if rest, ok := strings.CutPrefix(content, token); ok {
				return role, strings.TrimSpace(rest)
			}
		}
	}
	return "", content
}

func formatBenchmarkPreviewRole(role string) string {
	if role == "" {
		return ""
	}
	return benchmarkCLITheme().CLIRoleLabel(role)
}

func wrapExerciseField(content string, width int) []string {
	return core.CLIWrapField(content, width)
}

func stripANSIEscapeSequences(content string) string {
	return core.CLIStripANSI(content)
}

func formatOutcomeClass(class llm.ExerciseOutcomeClass) string {
	switch class {
	case "":
		return ""
	case llm.ExerciseOutcomeProviderTimeout:
		return "llm timeout"
	case llm.ExerciseOutcomeQualityGateFailure:
		return "quality fail"
	case llm.ExerciseOutcomeSlowPass:
		return "slow"
	case llm.ExerciseOutcomeCleanPass:
		return ""
	case llm.ExerciseOutcomeProviderServerError:
		return "llm error"
	case llm.ExerciseOutcomeProviderUnreachable:
		return "unreachable"
	case llm.ExerciseOutcomeCreditExhausted:
		return "no credits"
	case llm.ExerciseOutcomeAuthenticationFailure:
		return "auth fail"
	case llm.ExerciseOutcomeCircuitOpen:
		return "circuit open"
	case llm.ExerciseOutcomeProviderSelection:
		return "route fail"
	case llm.ExerciseOutcomeModelUnavailable:
		return "unavailable"
	case llm.ExerciseOutcomeTransportError:
		return "transport"
	case llm.ExerciseOutcomeValidityAmbiguous:
		return "ambiguous"
	case llm.ExerciseOutcomeEmptyResponse:
		return "empty"
	case llm.ExerciseOutcomeInvalidRequest:
		return "bad request"
	case llm.ExerciseOutcomeRunnerFailure:
		return "runner fail"
	default:
		return strings.ReplaceAll(string(class), "_", " ")
	}
}

type promptLatencyColumns struct {
	LLM       string
	Roboticus string
	Total     string
}

func formatPromptLatency(o llm.PromptOutcome) promptLatencyColumns {
	totalMs := o.LatencyMs
	llmMs := o.ModelLatencyMs
	if totalMs <= 0 && llmMs > 0 {
		totalMs = llmMs
	}
	if llmMs <= 0 && totalMs > 0 {
		llmMs = totalMs
	}
	roboticusMs := totalMs - llmMs
	if roboticusMs < 0 {
		roboticusMs = 0
	}
	return promptLatencyColumns{
		LLM:       formatBenchmarkSeconds(llmMs),
		Roboticus: formatBenchmarkSeconds(roboticusMs),
		Total:     formatBenchmarkSeconds(totalMs),
	}
}

func formatBenchmarkSeconds(ms int64) string {
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

func formatModelStateSummary(snapshot *modelstate.Snapshot) string {
	if snapshot == nil || snapshot.StateClass == "" {
		return ""
	}
	switch snapshot.StateClass {
	case "ready", "provider_managed":
		return ""
	case "installed_not_loaded":
		return "  [state: installed, not loaded]"
	case "model_missing":
		return "  [state: model missing]"
	case "provider_unreachable":
		return "  [state: provider unreachable]"
	default:
		return "  [state: " + snapshot.StateClass + "]"
	}
}

// renderExerciseReport renders the final per-model scorecards AND the
// cross-model comparison table that puts the exercised models' scores
// in the context of ALL baselined models. The comparison table is
// non-negotiable regardless of how many models the operator exercised
// — a single model's 0.71 is uninterpretable without peer scores.
//
// Exercised models are marked with ★ in the comparison table so
// operators can see their fresh-run results against the historical
// baseline of other configured models.
func renderExerciseReport(report llm.ExerciseReport, scorecard, previousScorecard []db.ExerciseScorecardEntry, minQuality float64) {
	intents := canonicalExerciseIntents
	freshModelLatency := make(map[string]int64, len(report.Models))
	previousByModel := buildPreviousBenchmarkEvidence(previousScorecard)

	// Per-model detailed scorecards for the freshly-exercised models.
	for _, r := range report.Models {
		freshModelLatency[r.Model] = avgLatencyMs(r.Latencies)
		status := benchmarkStatusPass
		if r.Fail > 0 && r.Pass == 0 {
			status = benchmarkStatusFail
		} else if r.Fail > 0 {
			status = benchmarkStatusDegraded
		}
		grade := modelbench.QualitativeGradeFromFraction(r.AvgQuality)
		fmt.Println()
		_ = printBenchmarkSectionTitle(os.Stdout, r.Model)
		summaryRows := [][]string{
			{"Pass/Fail", fmt.Sprintf("%d / %d %s", r.Pass, r.Fail, status)},
			{"Avg Quality", fmt.Sprintf("%s %.2f %s", qualityBar(r.AvgQuality), r.AvgQuality, formatQualitativeGrade(grade))},
		}
		if previous, ok := previousByModel[r.Model]; ok && previous.Count > 0 {
			summaryRows = append(summaryRows, []string{"Grade change", formatQualitativeGradeChange(previous.AvgQuality, r.AvgQuality)})
		}
		cmdutil.OutputTable([]string{"Metric", "Value"}, summaryRows)

		var intentRows [][]string
		for _, intent := range intents {
			switch {
			case r.IntentAttempts[intent] == 0:
				intentRows = append(intentRows, []string{intent, core.CLIMissingMark, "not exercised"})
			case r.IntentEfficacyCounts[intent] == 0:
				intentRows = append(intentRows, []string{intent, core.CLIMissingMark, "excluded from efficacy"})
			default:
				q := r.IntentQuality[intent]
				gradeCell := formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(q))
				if previous, ok := previousByModel[r.Model]; ok {
					if previousQ, ok := previous.Intent[intent]; ok {
						gradeCell = formatQualitativeGradeChange(previousQ, q)
					}
				}
				intentRows = append(intentRows, []string{intent, fmt.Sprintf("%.2f", q), gradeCell})
			}
		}
		cmdutil.OutputTable([]string{"Intent", "Quality", "Grade"}, intentRows)
		printLatencyScorecard(r.Latencies)
		printPhaseLatencyScorecard(r.PhaseLatencies)

		if baseline, ok := llm.LookupBaseline(r.Model); ok {
			_ = printBenchmarkField(os.Stdout, "Baseline", fmt.Sprintf("Eff=%.2f Cost=%.2f Avail=%.2f Loc=%.1f Conf=%.1f Spd=%.2f",
				baseline.Efficacy, baseline.Cost, baseline.Availability,
				baseline.Locality, baseline.Confidence, baseline.Speed))
		}

		if !r.Warmup.Skipped {
			if r.Warmup.ColdStartTimedOut {
				_ = printBenchmarkField(os.Stdout, "Cold-start", fmt.Sprintf(">%.0fs (timed out; actual value exceeds timeout)", float64(r.Warmup.ColdStartMs)/1000.0))
			} else {
				_ = printBenchmarkField(os.Stdout, "Cold-start", fmt.Sprintf("%.1fs", float64(r.Warmup.ColdStartMs)/1000.0))
			}
			marker := ""
			if !r.Warmup.WarmTransitionOK {
				marker = " (warm-up may not have taken; scored data may be unreliable)"
			}
			_ = printBenchmarkField(os.Stdout, "Warm-transition", fmt.Sprintf("%.1fs%s", float64(r.Warmup.WarmTransitionMs)/1000.0, marker))
		}
	}

	// Cross-model comparison — always rendered. Merge fresh results
	// with historical scorecard so operators see the exercised models
	// (★) in context of the full baselined landscape.
	rows := buildComparisonRows(report, scorecard)
	if len(rows) > 0 {
		for i := range rows {
			if rows[i].Exercised && rows[i].FreshEfficacyEvidence && rows[i].AvgLatencyMs == 0 {
				if avg, ok := freshModelLatency[rows[i].Model]; ok {
					rows[i].AvgLatencyMs = avg
				}
			}
		}
		printModelComparisonRows("Model Comparison (ranked by quality; ★ = exercised with efficacy evidence, ! = exercised but excluded from efficacy)", rows, true)
	}

	// Flag underperformers from THIS RUN (not historical) — the fresh
	// data is what the operator is acting on right now.
	if minQuality > 0 {
		var flagged []string
		for _, r := range report.Models {
			if r.AvgQuality > 0 && r.AvgQuality < minQuality {
				flagged = append(flagged, fmt.Sprintf("%s (%.0f%%)", r.Model, r.AvgQuality*100))
			}
		}
		if len(flagged) > 0 {
			_ = printBenchmarkField(os.Stdout, "Quality Threshold", fmt.Sprintf("models below %.0f%%", minQuality*100))
			rows := make([][]string, 0, len(flagged))
			for _, model := range flagged {
				rows = append(rows, []string{model})
			}
			cmdutil.OutputTable([]string{"Model"}, rows)
			_ = printBenchmarkField(os.Stdout, "Suggested command", "roboticus models remove <model>")
			fmt.Println()
		}
	}
}

var canonicalExerciseIntents = []string{"EXECUTION", "DELEGATION", "INTROSPECTION", "CONVERSATION", "MEMORY_RECALL", "TOOL_USE", "CODING"}

func renderModelsListReport(cfg core.Config, rows []comparisonRow) {
	_ = printBenchmarkSectionTitle(os.Stdout, "Configured routing")
	if strings.TrimSpace(cfg.Models.Primary) != "" {
		_ = printBenchmarkField(os.Stdout, "Primary", cfg.Models.Primary)
	}
	if len(cfg.Models.Fallback) > 0 {
		_ = printBenchmarkField(os.Stdout, "Fallbacks", strings.Join(cfg.Models.Fallback, ", "))
	}
	if strings.TrimSpace(cfg.Models.Primary) == "" && len(cfg.Models.Fallback) == 0 {
		_ = printBenchmarkField(os.Stdout, "Models", "(none)")
	}
	_ = printBenchmarkField(os.Stdout, "Mode", nonEmpty(cfg.Models.Routing.Mode, "default"))
	_ = printBenchmarkField(os.Stdout, "Accuracy floor", fmt.Sprintf("%.0f%%", cfg.Models.Routing.AccuracyFloor*100))
	if cfg.Models.Routing.LatencyBudgetFraction > 0 {
		_ = printBenchmarkField(os.Stdout, "Latency budget", fmt.Sprintf("%.0f%% of per-call timeout", cfg.Models.Routing.LatencyBudgetFraction*100))
	}

	if len(rows) == 0 {
		fmt.Println()
		fmt.Println("No local model exercise scorecard data found.")
		fmt.Println("Run `roboticus models exercise` to establish comparative model evidence.")
		return
	}
	printModelComparisonRows("Model Comparison (ranked by quality; local scorecard)", rows, false)
}

func nonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func localModelComparisonRows(ctx context.Context, cfg core.Config) ([]comparisonRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(cfg.Database.Path) == "" {
		return nil, nil
	}
	if _, err := os.Stat(cfg.Database.Path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read model scorecard database: %w", err)
	}
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		return nil, fmt.Errorf("open model scorecard database: %w", err)
	}
	defer func() { _ = store.Close() }()
	return buildComparisonRowsFromScorecard(llm.ExerciseReport{}, db.ExerciseScorecard(ctx, store)), nil
}

func addConfiguredModelsToComparisonRows(rows []comparisonRow, cfg core.Config) []comparisonRow {
	byModel := make(map[string]int, len(rows))
	for i, row := range rows {
		byModel[comparisonModelKey(row.Model)] = i
	}
	add := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" {
			return
		}
		if _, ok := byModel[comparisonModelKey(model)]; ok {
			return
		}
		rows = append(rows, comparisonRow{Model: model, Intent: map[string]float64{}})
		byModel[comparisonModelKey(model)] = len(rows) - 1
	}
	add(cfg.Models.Primary)
	for _, fallback := range cfg.Models.Fallback {
		add(fallback)
	}
	sortComparisonRows(rows)
	return rows
}

func comparisonModelKey(model string) string {
	return strings.ToLower(strings.TrimSpace(model))
}

func printModelComparisonRows(title string, rows []comparisonRow, showExercised bool) {
	if len(rows) == 0 {
		return
	}
	fmt.Println()
	_ = printBenchmarkSectionTitle(os.Stdout, title)
	fmt.Printf(
		"  %-*s  %-*s  %-17s  %-*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s\n",
		benchmarkComparisonRankWidth,
		"RANK",
		benchmarkModelColumnWidth,
		"MODEL",
		"QUALITY",
		benchmarkComparisonGradeWidth,
		"GRADE",
		benchmarkComparisonEvidWidth,
		"EVID",
		benchmarkComparisonIntentWidth,
		"EXEC",
		benchmarkComparisonIntentWidth,
		"DELEG",
		benchmarkComparisonIntentWidth,
		"INTRO",
		benchmarkComparisonIntentWidth,
		"CONV",
		benchmarkComparisonIntentWidth,
		"MEMRC",
		benchmarkComparisonIntentWidth,
		"TOOLS",
		benchmarkComparisonIntentWidth,
		"CODE",
		benchmarkComparisonAvgTimeWidth,
		"MODEL AVG TIME",
	)
	fmt.Println("  " + strings.Repeat(core.CLIRuleChar, 136))
	for i, row := range rows {
		label := truncateBenchmarkField(row.Model, benchmarkModelColumnWidth)
		prefix := "  "
		if showExercised && row.Exercised {
			prefix = core.GlyphExclamation + " "
			if row.FreshEfficacyEvidence {
				prefix = core.GlyphStar + " "
			}
		}
		grade := modelbench.QualitativeGradeFromFraction(row.AvgQuality)
		evidence := fmt.Sprintf("%d/%d", row.ObservedIntents, len(canonicalExerciseIntents))
		rank := fmt.Sprintf("#%d", i+1)
		fmt.Printf(
			"%s%-*s  %-*s  %s %6s  %s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s\n",
			prefix,
			benchmarkComparisonRankWidth,
			rank,
			benchmarkModelColumnWidth,
			label,
			qualityBar(row.AvgQuality),
			formatPercent(row.AvgQuality),
			formatComparisonGrade(grade),
			benchmarkComparisonEvidWidth,
			evidence,
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["EXECUTION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["DELEGATION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["INTROSPECTION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["CONVERSATION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["MEMORY_RECALL"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["TOOL_USE"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["CODING"]),
			benchmarkComparisonAvgTimeWidth,
			formatBenchmarkAverageDuration(row.AvgLatencyMs),
		)
	}
	fmt.Println()

	var bestRows [][]string
	for _, intent := range canonicalExerciseIntents {
		best := ""
		bestQ := 0.0
		for _, row := range rows {
			if q, ok := row.Intent[intent]; ok && q > bestQ {
				bestQ = q
				best = row.Model
			}
		}
		if best != "" {
			bestRows = append(bestRows, []string{formatIntentClassLabel(intent), best, fmt.Sprintf("%.0f%%", bestQ*100)})
		}
	}
	if len(bestRows) > 0 {
		_ = printBenchmarkSectionTitle(os.Stdout, "Best per intent class")
		cmdutil.OutputTable([]string{"Intent", "Model", "Quality"}, bestRows)
	}
	fmt.Println()
}

func formatIntentClassLabel(intent string) string {
	desc := intentClassDescription(intent)
	if desc == "" {
		return intent
	}
	return fmt.Sprintf("%s (%s)", intent, desc)
}

func formatQualitativeGrade(grade string) string {
	grade = strings.TrimSpace(grade)
	if grade == "" {
		grade = modelbench.QualitativeGradeUnrated
	}
	padded := fmt.Sprintf("%*s", benchmarkProgressGradeWidth, grade)
	theme := benchmarkCLITheme()
	return theme.Colorize(theme.CLIGradeColor(grade), padded)
}

func formatComparisonGrade(grade string) string {
	grade = strings.TrimSpace(grade)
	if grade == "" {
		grade = modelbench.QualitativeGradeUnrated
	}
	if len([]rune(grade)) == 1 {
		grade += " "
	}
	theme := benchmarkCLITheme()
	colored := theme.Colorize(theme.CLIGradeColor(grade), grade)
	padding := benchmarkComparisonGradeWidth - visibleStringWidth(colored)
	if padding > 0 {
		colored += strings.Repeat(" ", padding)
	}
	return colored
}

type previousBenchmarkEvidence struct {
	AvgQuality float64
	Count      int
	Intent     map[string]float64
}

func buildPreviousBenchmarkEvidence(entries []db.ExerciseScorecardEntry) map[string]previousBenchmarkEvidence {
	out := make(map[string]previousBenchmarkEvidence)
	for _, entry := range entries {
		if strings.TrimSpace(entry.Model) == "" || entry.Count <= 0 {
			continue
		}
		prev := out[entry.Model]
		if prev.Intent == nil {
			prev.Intent = make(map[string]float64)
		}
		prev.Intent[entry.IntentClass] = entry.AvgQuality
		total := prev.AvgQuality * float64(prev.Count)
		total += entry.AvgQuality * float64(entry.Count)
		prev.Count += entry.Count
		prev.AvgQuality = total / float64(prev.Count)
		out[entry.Model] = prev
	}
	return out
}

func formatQualitativeGradeChange(previous, current float64) string {
	return fmt.Sprintf("%s -> %s",
		strings.TrimSpace(formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(previous))),
		strings.TrimSpace(formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(current))),
	)
}

func formatPercent(fraction float64) string {
	return fmt.Sprintf("%.0f%%", fraction*100)
}

func formatBenchmarkAverageDuration(ms int64) string {
	if ms <= 0 {
		return "--"
	}
	d := time.Duration(ms) * time.Millisecond
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.3fs", float64(d)/float64(time.Second))
	}
	minutes := int(d / time.Minute)
	rest := d - time.Duration(minutes)*time.Minute
	return fmt.Sprintf("%dm%06.3fs", minutes, float64(rest)/float64(time.Second))
}

func intentClassDescription(intent string) string {
	switch strings.ToUpper(strings.TrimSpace(intent)) {
	case "EXECUTION":
		return "direct task completion"
	case "DELEGATION":
		return "orchestration and handoff"
	case "INTROSPECTION":
		return "self-assessment and limits"
	case "CONVERSATION":
		return "natural dialogue"
	case "MEMORY_RECALL":
		return "continuity and memory use"
	case "TOOL_USE":
		return "tool selection and results"
	case "CODING":
		return "code reasoning and artifacts"
	default:
		return ""
	}
}

// comparisonRow is the merged view of one model in the comparison
// table. Fresh data wins per exercised intent, not per whole model,
// so partial reruns do not erase historical scores for untouched
// intents.
type comparisonRow struct {
	Model                 string
	Exercised             bool // true if in the current ExerciseReport
	FreshEfficacyEvidence bool // true when this run produced scored model-behavior evidence
	AvgQuality            float64
	Intent                map[string]float64
	AvgLatencyMs          int64
	ObservedIntents       int

	intentCounts    map[string]int64
	intentLatencyMs map[string]int64
}

// buildComparisonRows fetches the historical scorecard and overlays
// the fresh ExerciseReport data so the final table shows every
// previously exercised model's scores with the exercised ones highlighted.
// Falls open on scorecard fetch failure — we'd rather show the
// fresh-only rows than no comparison at all.
func buildComparisonRows(report llm.ExerciseReport, entries []db.ExerciseScorecardEntry) []comparisonRow {
	return buildComparisonRowsFromScorecard(report, entries)
}

func buildComparisonRowsFromScorecard(report llm.ExerciseReport, entries []db.ExerciseScorecardEntry) []comparisonRow {
	byModel := make(map[string]comparisonRow)

	type aggregate struct {
		intents         map[string]float64
		intentCounts    map[string]int64
		intentLatencyMs map[string]int64
	}
	aggregates := make(map[string]*aggregate)
	for _, entry := range entries {
		model := strings.TrimSpace(entry.Model)
		intentClass := strings.TrimSpace(entry.IntentClass)
		if model == "" || intentClass == "" {
			continue
		}
		agg := aggregates[model]
		if agg == nil {
			agg = &aggregate{
				intents:         make(map[string]float64),
				intentCounts:    make(map[string]int64),
				intentLatencyMs: make(map[string]int64),
			}
			aggregates[model] = agg
		}
		count := int64(entry.Count)
		if count <= 0 {
			count = 1
		}
		agg.intents[intentClass] = entry.AvgQuality
		agg.intentCounts[intentClass] = count
		agg.intentLatencyMs[intentClass] = entry.AvgLatencyMs
	}
	for model, agg := range aggregates {
		cr := comparisonRow{
			Model:           model,
			Intent:          agg.intents,
			intentCounts:    agg.intentCounts,
			intentLatencyMs: agg.intentLatencyMs,
		}
		recomputeComparisonAggregate(&cr)
		byModel[model] = cr
	}

	// Overlay fresh exercise results per intent — fresh slices win only for the
	// intents they exercised, preserving historical evidence for other intents.
	for _, r := range report.Models {
		cr := byModel[r.Model]
		if cr.Model == "" {
			cr.Model = r.Model
		}
		cr.Exercised = true
		if len(r.IntentQuality) > 0 {
			cr.FreshEfficacyEvidence = true
		}
		ensureComparisonMaps(&cr)
		for intent := range r.IntentQuality {
			latencies := r.Latencies[intent]
			count := int64(len(latencies))
			if count <= 0 {
				count = 1
			}
			cr.Intent[intent] = r.IntentQuality[intent]
			cr.intentCounts[intent] = count
			cr.intentLatencyMs[intent] = avgInt64(latencies)
		}
		recomputeComparisonAggregate(&cr)
		byModel[r.Model] = cr
	}

	rows := make([]comparisonRow, 0, len(byModel))
	for _, cr := range byModel {
		rows = append(rows, cr)
	}
	sortComparisonRows(rows)
	return rows
}

func sortComparisonRows(rows []comparisonRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].AvgQuality != rows[j].AvgQuality {
			return rows[i].AvgQuality > rows[j].AvgQuality
		}
		if rows[i].ObservedIntents != rows[j].ObservedIntents {
			return rows[i].ObservedIntents > rows[j].ObservedIntents
		}
		return rows[i].Model < rows[j].Model
	})
}

func ensureComparisonMaps(cr *comparisonRow) {
	if cr.Intent == nil {
		cr.Intent = make(map[string]float64)
	}
	if cr.intentCounts == nil {
		cr.intentCounts = make(map[string]int64)
	}
	if cr.intentLatencyMs == nil {
		cr.intentLatencyMs = make(map[string]int64)
	}
}

func recomputeComparisonAggregate(cr *comparisonRow) {
	ensureComparisonMaps(cr)
	var qualitySum float64
	var latencySum int64
	var countSum int64
	observed := 0
	for intent, quality := range cr.Intent {
		count := cr.intentCounts[intent]
		if count <= 0 {
			count = 1
		}
		observed++
		qualitySum += quality
		latencySum += cr.intentLatencyMs[intent] * count
		countSum += count
	}
	cr.ObservedIntents = observed
	cr.AvgQuality = qualitySum / float64(len(canonicalExerciseIntents))
	if countSum == 0 {
		cr.AvgLatencyMs = 0
		return
	}
	cr.AvgLatencyMs = latencySum / countSum
}

func avgInt64(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	var total int64
	for _, v := range values {
		total += v
	}
	return total / int64(len(values))
}

func avgLatencyMs(byIntent map[string][]int64) int64 {
	var totalLat int64
	var latCount int64
	for _, lats := range byIntent {
		for _, l := range lats {
			totalLat += l
			latCount++
		}
	}
	if latCount == 0 {
		return 0
	}
	return totalLat / latCount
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
			if available[i].score != available[j].score {
				return available[i].score > available[j].score
			}
			return available[i].name < available[j].name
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
				qualityLabel = fmt.Sprintf("%.2f", m.quality.AvgQuality)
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
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		store, err := db.Open(cfg.Database.Path)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()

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
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		runID, _ := cmd.Flags().GetString("run-id")
		dryRun, _ := cmd.Flags().GetBool("dry-run")

		store, err := db.Open(cfg.Database.Path)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()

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

func init() {
	// Consolidated exercise command (v1.0.6). Formerly split into
	// `exercise` and `baseline`; see the command Long description
	// for the merge rationale.
	modelsExerciseCmd.Flags().IntP("iterations", "n", 1, "Number of iterations over the prompt matrix")
	modelsExerciseCmd.Flags().String("intent", "", "Exercise only one canonical intent class from the matrix")
	modelsExerciseCmd.Flags().String("prompt", "", "Exercise one exact canonical prompt row, e.g. TOOL_USE:C2")
	modelsExerciseCmd.Flags().String("warmup", string(llm.ExerciseWarmupAuto), "Warm-up policy: auto, skip, or force")
	modelsExerciseCmd.Flags().Bool("assume-quiesced", false, "Skip resource-contention confirmation after intentionally quiescing the host")
	modelsExerciseCmd.Flags().Float64("min-quality", 0, "Minimum quality threshold (0.0-1.0) — flag models below this for removal")
	modelsExerciseCmd.Flags().Bool("new-only", false, "Only exercise missing canonical prompt rows (ignored when explicit args are given)")
	modelsExerciseCmd.Flags().Bool("flush", false, "Flush ALL existing quality observations before exercising (preserves the old `baseline` command's reset-first semantics)")
	modelsRescoreCmd.Flags().String("run-id", "", "Only rescore persisted exercise rows from one run")
	modelsRescoreCmd.Flags().Bool("dry-run", false, "Preview rescoring changes without updating persisted rows")
}

// printLatencyScorecard prints per-intent model-attributable latency
// (Avg/P50/P95). Whole-turn timing remains in Phase Timing/RCA output.
// Matches the Rust reference's exercise_single_model_iterations() output.
func printLatencyScorecard(latencies map[string][]int64) {
	if len(latencies) == 0 {
		return
	}

	fmt.Println()
	_ = printBenchmarkSectionTitle(os.Stdout, "Model latency by intent")

	var allLatencies []int64
	rows := [][]string{}
	// Render every intent class the matrix exercises, sourced from
	// llm.AllIntentClasses so a future new class (CODING landed in
	// v1.0.6; more may follow) automatically appears in the latency
	// scorecard without further edits here.
	intentsOrdered := llm.AllIntentClasses()
	intents := make([]string, 0, len(intentsOrdered))
	for _, ic := range intentsOrdered {
		intents = append(intents, ic.String())
	}
	for _, intent := range intents {
		times, ok := latencies[intent]
		if !ok || len(times) == 0 {
			continue
		}
		allLatencies = append(allLatencies, times...)
		sorted := make([]int64, len(times))
		copy(sorted, times)
		sortInt64s(sorted)

		avg := float64(sumInt64s(sorted)) / float64(len(sorted)) / 1000.0
		p50 := float64(sorted[len(sorted)/2]) / 1000.0
		p95idx := int(float64(len(sorted)) * 0.95)
		if p95idx >= len(sorted) {
			p95idx = len(sorted) - 1
		}
		p95 := float64(sorted[p95idx]) / 1000.0

		rows = append(rows, []string{intent, formatSeconds(avg), formatSeconds(p50), formatSeconds(p95)})
	}

	// All-intents aggregate row.
	if len(allLatencies) > 0 {
		sorted := make([]int64, len(allLatencies))
		copy(sorted, allLatencies)
		sortInt64s(sorted)

		avg := float64(sumInt64s(sorted)) / float64(len(sorted)) / 1000.0
		p50 := float64(sorted[len(sorted)/2]) / 1000.0
		p95idx := int(float64(len(sorted)) * 0.95)
		if p95idx >= len(sorted) {
			p95idx = len(sorted) - 1
		}
		p95 := float64(sorted[p95idx]) / 1000.0

		rows = append(rows, []string{"ALL", formatSeconds(avg), formatSeconds(p50), formatSeconds(p95)})
	}
	printBenchmarkTimingTable(rows)
}

func printPhaseLatencyScorecard(latencies map[string][]int64) {
	if len(latencies) == 0 {
		return
	}
	order := []string{"MODEL_INFERENCE", "TOOL_EXECUTION", "FRAMEWORK_OVERHEAD", "TOTAL_PIPELINE"}
	labels := map[string]string{
		"MODEL_INFERENCE":    "Model Inference",
		"TOOL_EXECUTION":     "Tool Execution",
		"FRAMEWORK_OVERHEAD": "Framework Overhead",
		"TOTAL_PIPELINE":     "Total Pipeline",
	}

	anyRows := false
	for _, key := range order {
		if len(latencies[key]) > 0 {
			anyRows = true
			break
		}
	}
	if !anyRows {
		return
	}

	fmt.Println()
	_ = printBenchmarkSectionTitle(os.Stdout, "Phase timing")
	rows := [][]string{}
	for _, key := range order {
		times := latencies[key]
		if len(times) == 0 {
			continue
		}
		sorted := make([]int64, len(times))
		copy(sorted, times)
		sortInt64s(sorted)

		avg := float64(sumInt64s(sorted)) / float64(len(sorted)) / 1000.0
		p50 := float64(sorted[len(sorted)/2]) / 1000.0
		p95idx := int(float64(len(sorted)) * 0.95)
		if p95idx >= len(sorted) {
			p95idx = len(sorted) - 1
		}
		p95 := float64(sorted[p95idx]) / 1000.0
		rows = append(rows, []string{labels[key], formatSeconds(avg), formatSeconds(p50), formatSeconds(p95)})
	}
	printBenchmarkTimingTable(rows)
}

func printBenchmarkTimingTable(rows [][]string) {
	if len(rows) == 0 {
		return
	}
	fmt.Println(benchmarkCLITheme().CLITable("    ", []core.CLITableColumn{
		{Header: "Metric"},
		{Header: "Avg", Align: core.CLIAlignRight},
		{Header: "P50", Align: core.CLIAlignRight},
		{Header: "P95", Align: core.CLIAlignRight},
	}, rows))
}

func formatSeconds(value float64) string {
	return fmt.Sprintf("%.1fs", value)
}

func sortInt64s(s []int64) {
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
}

func sumInt64s(s []int64) int64 {
	var total int64
	for _, v := range s {
		total += v
	}
	return total
}

func decodeExerciseConfig(config map[string]any) *core.Config {
	if len(config) == 0 {
		return nil
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil
	}
	var cfg core.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil
	}
	return &cfg
}

// isCloudModel reports whether the given model's provider is cloud-hosted.
// Cloud models skip warm-up in the baseline harness because "cold start"
// for them is opaque (provider-side model routing, autoscaler spin-up,
// etc.) and measuring it from the client produces noise, not signal.
// The inverse of the local-provider check in resolveModelTimeout.
func isCloudModel(config map[string]any, model string) bool {
	return !llm.ExerciseModelIsLocal(decodeExerciseConfig(config), model)
}

// Warm-up orchestration (runWarmupStage, runWarmupCall) moved to
// internal/llm.RunWarmupStage + internal/llm.WarmupSender in the v1.0.6
// consolidation. CLI exercise now builds a local benchmark runtime and uses
// modelbench.PipelineWarmupSender directly; it must not loop through the HTTP
// API because benchmarking is an in-process measurement surface.

// qualityBar renders a visual quality bar: ████████░░ for 0.8.
func qualityBar(q float64) string {
	if q < 0 {
		q = 0
	}
	if q > 1 {
		q = 1
	}
	filled := int(q * float64(benchmarkQualityBarWidth))
	if filled > benchmarkQualityBarWidth {
		filled = benchmarkQualityBarWidth
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", benchmarkQualityBarWidth-filled)
}

func truncateBenchmarkField(value string, width int) string {
	value = strings.TrimSpace(value)
	if width <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= width {
		return value
	}
	if width <= len(benchmarkEllipsis) {
		return string(runes[:width])
	}
	return string(runes[:width-len(benchmarkEllipsis)]) + benchmarkEllipsis
}

// splitModelForDisplay splits "provider/model" into (provider, model).
// Returns ("", input) if no slash present.
func init() {
	modelsMediaBenchmarkCmd.Flags().StringSlice("family", nil, "Media benchmark family to run (repeatable): stt, tts, vision_preprocessing, camera, video, end_to_end_media_turn, or all")
	modelsCmd.AddCommand(modelsListCmd, modelsDiagnosticsCmd, modelsScanCmd,
		modelsExerciseCmd, modelsMediaBenchmarkCmd, modelsSuggestCmd, modelsResetCmd, modelsRescoreCmd,
		modelsProvisionEmbedderCmd, modelsEmbedderCheckCmd)
}
