// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"roboticus/internal/modelsampler"
	"roboticus/internal/modelstate"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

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
					snapshot := modelsampler.Sample(ctx, exerciseCfg, model)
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
