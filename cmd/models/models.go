package models

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
)

const (
	benchmarkStatusPass     = "PASS"
	benchmarkStatusFail     = "FAIL"
	benchmarkStatusDegraded = "DEGRADED"

	benchmarkQualityBarWidth      = 10
	benchmarkModelColumnWidth     = 30
	benchmarkPromptPreviewRunes   = 180
	benchmarkPromptPreviewWidth   = 68
	benchmarkProgressModelWidth   = 18
	benchmarkProgressPromptWidth  = 18
	benchmarkProgressStatusWidth  = 5
	benchmarkProgressOutcomeWidth = 13
	benchmarkProgressQualityWidth = 5
	benchmarkProgressGradeWidth   = 2
	benchmarkProgressLLMWidth     = 8
	// benchmarkProgressPrefillWidth holds the prompt-evaluation share of LLM time. It sits
	// next to LLM because the pair is the whole point: LLM alone cannot say whether a slow
	// row was slow to read the prompt or slow to write the answer, and those need opposite
	// fixes. Wide enough for "120.5s".
	benchmarkProgressPrefillWidth = 7
	// benchmarkProgressTokensWidth holds throughput on its own, wide enough for a
	// four-digit rate so a fast host cannot overflow it back into the neighbours.
	benchmarkProgressTokensWidth    = 5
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
	benchmarkComparisonRouteWidth   = 5
)

var modelsCmd = &cobra.Command{
	Use:   "models",
	Short: "Query available models and routing diagnostics",
}

var modelsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List model scorecards and routing strategy",
	Long: `List configured routing and the local model exercise scorecard comparison.

By default the comparison table shows only active models: entries in the
configured primary/fallback chain whose provider is present in config.
Historical scorecard rows for removed models or providers no longer in config
are hidden unless --include-inactive is set.`,
	RunE: func(cmd *cobra.Command, args []string) error {

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		rows, err := localModelComparisonRows(cmd.Context(), cfg)
		if err != nil {
			return err
		}
		rows = addConfiguredModelsToComparisonRows(rows, cfg)
		rows = markRoutingModels(rows, cfg)
		includeInactive, _ := cmd.Flags().GetBool("include-inactive")
		if !includeInactive {
			rows = filterActiveComparisonRows(rows, cfg)
		}
		renderModelsListReport(cfg, rows, includeInactive)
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

func init() {
	// Consolidated exercise command (v1.0.6). Formerly split into
	// `exercise` and `baseline`; see the command Long description
	// for the merge rationale.
	modelsEmbedderCheckCmd.Flags().Bool("hold", false, "Run the command after -- with a validated bundled embedder live (reused if already live, else started and stopped afterwards)")
	modelsExerciseCmd.Flags().IntP("iterations", "n", 1, "Number of iterations over the prompt matrix")
	modelsExerciseCmd.Flags().String("intent", "", "Exercise only one canonical intent class from the matrix")
	modelsExerciseCmd.Flags().String("prompt", "", "Exercise one exact canonical prompt row, e.g. TOOL_USE:C2")
	modelsExerciseCmd.Flags().String("warmup", string(llm.ExerciseWarmupAuto), "Warm-up policy: auto, skip, or force")
	modelsExerciseCmd.Flags().Bool("assume-quiesced", false, "Skip resource-contention confirmation after intentionally quiescing the host")
	modelsExerciseCmd.Flags().Bool("non-interactive", false, "Do not pause for interactive stdin confirmation on framework faults")
	modelsExerciseCmd.Flags().Float64("min-quality", 0, "Minimum quality threshold (0.0-1.0): flag models below this for removal")
	modelsExerciseCmd.Flags().Bool("new-only", false, "Only exercise missing canonical prompt rows (ignored when explicit args are given)")
	modelsExerciseCmd.Flags().Bool("flush", false, "Flush ALL existing quality observations before exercising (preserves the old `baseline` command's reset-first semantics)")
	modelsExerciseCmd.Flags().Int("cloud-parallelism", 6, "Max cloud models to exercise concurrently (remote compute; local models always run one at a time, overlapping the cloud lane). 1 = fully sequential.")
	modelsReseedBaselinesCmd.Flags().String("exclude-provider", "", "Comma-separated provider prefixes to omit from the emitted baselines (e.g. ollama), for deployment-specific entries you don't want shipped as cold-start priors")
	modelsRescoreCmd.Flags().String("run-id", "", "Only rescore persisted exercise rows from one run")
	modelsRescoreCmd.Flags().Bool("dry-run", false, "Preview rescoring changes without updating persisted rows")
	modelsCheckCmd.Flags().Bool("live", false, "Send one minimal completion probe to each chain entry and report latency")
	modelsCheckCmd.Flags().Bool("json", false, "Emit machine-readable JSON output")
}

func init() {
	modelsListCmd.Flags().Bool("include-inactive", false, "Include scorecard rows for models not in routing or whose provider is no longer in config")
	modelsMediaBenchmarkCmd.Flags().StringSlice("family", nil, "Media benchmark family to run (repeatable): stt, tts, vision_preprocessing, camera, video, end_to_end_media_turn, or all")
	modelsGCCmd.Flags().Bool("yes", false, "Delete the orphaned weights (default is a dry run that only lists them)")
	// `suggest` and `whichllm` are folded into `recommend` (--scan / --discover).
	modelsCmd.AddCommand(modelsListCmd, modelsCheckCmd, modelsDiagnosticsCmd, modelsScanCmd,
		modelsExerciseCmd, modelsMediaBenchmarkCmd, modelsRemoveCmd, modelsGCCmd, modelsResetCmd, modelsRescoreCmd,
		modelsProvisionEmbedderCmd, modelsEmbedderCheckCmd, modelsRecommendCmd, modelsReseedBaselinesCmd, modelsCatalogCmd, modelsChurnCmd)
}
