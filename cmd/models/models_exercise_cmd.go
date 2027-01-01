// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"roboticus/internal/modelsampler"
	"roboticus/internal/modelstate"
	"roboticus/internal/pipeline"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

// exerciseResultBatchSize is how many scored prompt rows the exercise buffers before
// flushing them to state.db in ONE transaction. Batching keeps the SQLite writer lock
// held briefly and INFREQUENTLY so a concurrent daemon's API handlers are not starved
// (the observed wedge). Small enough that a crash loses few (re-runnable) rows.
const exerciseResultBatchSize = 16

// exerciseResultFlushInterval bounds how long a scored row sits unflushed. A local
// exercise scores rows tens of seconds apart, so the count trigger alone leaves a
// full batch (up to 15 rows) at risk for minutes — a 2026-07-17 kernel panic
// vaporized 4 scored rows this way. The time trigger flushes a partial batch that
// has waited this long, so a crash on a slow run costs ~one row; a fast cloud burst
// still hits the count trigger first, preserving the batched-writer-lock contention
// fix (2efae7cf).
const exerciseResultFlushInterval = 10 * time.Second

// shouldFlushExerciseBuf decides whether the buffered scored rows should be
// persisted now: when the batch is full (count trigger, contention-bounded) OR a
// non-empty partial batch has waited past the flush interval (time trigger,
// crash-loss-bounded). An empty buffer never flushes.
func shouldFlushExerciseBuf(bufLen int, sinceLastFlush time.Duration) bool {
	if bufLen <= 0 {
		return false
	}
	return bufLen >= exerciseResultBatchSize || sinceLastFlush >= exerciseResultFlushInterval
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
comparison table is ALWAYS shown, absolute scores are meaningless without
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
		nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
		cloudParallelism, _ := cmd.Flags().GetInt("cloud-parallelism")
		if cloudParallelism < 1 {
			cloudParallelism = 1
		}
		if err := confirmBenchmarkQuiescedEnvironment(cmd, assumeQuiesced); err != nil {
			return err
		}

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		// A long exercise shares state.db with a daemon on the same instance. Batched
		// result writes (below) keep that from wedging the daemon, but contention can
		// still skew the measurement -- warn so the operator can quiesce for the
		// cleanest baseline.
		warnIfDaemonRunningOnInstance(cmd, &cfg)
		config := exerciseConfigMap(cfg)
		exerciseCfg := &cfg
		store, closeStore, err := cmdutil.OpenRuntimeStore(&cfg)
		if err != nil {
			return err
		}
		defer closeStore()

		plans, err := resolveExercisePlan(cmd.Context(), cfg, store, args, newOnly, intentFilter, promptFilter)
		if err != nil {
			return err
		}
		models := exercisePlanModels(plans)
		if len(models) == 0 {
			fmt.Println("  No models to exercise.")
			return nil
		}

		// Close any orphaned (aborted/crashed) runs first so a stale 'running' row
		// can't falsely block, then apply the cross-process duplicate guard: the
		// dashboard UI (and other CLI runs) record a running baseline_run in the shared
		// DB. Refuse to benchmark a model already being exercised elsewhere — concurrent
		// runs of the same model interleave scorecard writes. Skip duplicates, run the rest.
		_, _ = db.CloseOrphanedBenchmarks(cmd.Context(), store, db.DefaultBenchmarkStaleAfter)
		if running, err := db.RunningBenchmarks(cmd.Context(), store, db.DefaultBenchmarkStaleAfter); err == nil && len(running) > 0 {
			kept := plans[:0]
			for _, p := range plans {
				if rb, ok := running[p.Model]; ok {
					fmt.Fprintf(os.Stderr, "  skipping %s: a benchmark is already underway (run %s, started by %s at %s); let it finish or cancel it first\n", p.Model, rb.RunID, rb.Initiator, rb.StartedAt)
					continue
				}
				kept = append(kept, p)
			}
			plans = kept
			models = exercisePlanModels(plans)
			if len(models) == 0 {
				fmt.Println("  All requested models are already being benchmarked elsewhere; nothing to do.")
				return nil
			}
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
		// From here to the end of the scorecard, this command OWNS the terminal: every line is
		// part of a structured table. Log output is diverted to the instance log file for the
		// duration, because stdout and stderr interleave and an ERR line landing inside the
		// results reads as the application failing rather than as a warning that occurred. It is
		// diverted rather than SUPPRESSED so nothing is destroyed: the count is reported once,
		// below the table, pointing at the file.
		restoreLogging, loggedErrors := core.DivertLoggingToFile(
			core.ResolveDaemonLogFilePath(cfg.Server.LogDir))
		defer restoreLogging()

		// Say so before the wait. Building the runtime starts the bundled chat host when
		// nothing is serving, and a cold start provisions a GGUF and loads several gigabytes
		// of weights: minutes of silence that reads as a hang.
		if _, enabled := llm.EffectiveChatHost(&cfg); enabled {
			printBenchmarkStartingLocalHost(cmd.OutOrStdout())
		}
		// finalize closes the run row that startExerciseRun opened. Every exit after that point
		// must call it, or the row stays "running" and blocks the next run of the same models.
		finalize := func() {
			if err := completeExerciseRun(context.Background(), store, cfg, runID, runStatus, runNotes, models); err != nil {
				fmt.Fprintf(os.Stderr, "  warning: failed to finalize exercise run %s: %v\n", runID, err)
			}
		}
		runtime, err := daemon.NewBenchmarkRuntime(cmd.Context(), &cfg, store)
		if err != nil {
			runStatus = "failed"
			runNotes = err.Error()
			finalize()
			return err
		}
		defer runtime.Close()
		defer finalize()

		// Concurrency policy (see --cloud-parallelism): CLOUD models exercise in
		// parallel — they are remote compute, bounded only so the local scoring/DB
		// writer isn't swamped; LOCAL models exercise one at a time — they contend
		// for the same GPU/CPU; a local model MAY overlap with cloud models. So a
		// slow local leg runs alongside the cloud leg instead of blocking it.
		var (
			mu         sync.Mutex // guards persistErr, report.Models, resultBuf, lastFlush, and the progress/scorecard writer
			persistErr error
			report     = llm.ExerciseReport{}
			resultBuf  []db.ExerciseResultRow // scored rows buffered for batched persistence (flushed under mu)
			// resourceSnaps keeps every host sample the run was measured under, so the
			// summary can say whether the host was fit to measure on.
			resourceSnaps []hostresources.Snapshot
			ledgerFaults  []string
			lastFlush     = time.Now() // for the #9 time-based flush trigger
		)
		// flushResultBuf persists the buffered rows in ONE transaction. Caller MUST hold mu.
		// Uses cmd.Context() (not runCtx) so a cancellation still flushes already-scored rows.
		flushResultBuf := func() {
			if len(resultBuf) == 0 || persistErr != nil {
				return
			}
			if err := db.InsertExerciseResults(cmd.Context(), store, resultBuf); err != nil {
				persistErr = err
				return
			}
			resultBuf = resultBuf[:0]
			lastFlush = time.Now()
		}
		// unreachableLocalProviders is touched only by the serialized local lane
		// (cloud models skip the IsLocal-gated unreachable path), so it needs no lock.
		unreachableLocalProviders := make(map[string]struct{})

		// Signal-aware run context: SIGINT/SIGTERM (Ctrl-C, `timeout`, `kill`) cancels
		// the loop instead of killing the process, so the deferred completeExerciseRun
		// still fires and the baseline_run is closed as 'canceled' (line ~335 maps
		// context.Canceled -> "canceled") rather than orphaned 'running'. Only SIGKILL
		// can still orphan a run; the staleness hygiene is the backstop for that.
		sigCtx, stopSignals := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stopSignals()
		runCtx, cancelRun := context.WithCancel(sigCtx)
		defer cancelRun()
		// Install the framework-fault decision channel only when there is someone to ask. A
		// scripted or cron invocation has no operator, so it keeps today's behaviour: the run
		// continues and every faulted row still carries its FrameworkFault. Blocking an
		// unattended sweep forever on an unanswerable prompt would be a worse failure than the
		// one being reported.
		if !nonInteractive && !assumeQuiesced && stdinIsTerminal() {
			runCtx = llm.WithBenchmarkFaultAuthorizer(runCtx, newBenchmarkFaultPrompt(os.Stdin, os.Stdout))
		}
		var (
			errOnce  sync.Once
			firstErr error
		)
		recordErr := func(err error) {
			if err == nil {
				return
			}
			errOnce.Do(func() { firstErr = err; cancelRun() })
		}

		buildReq := func(plan exerciseModelPlan) llm.ExerciseRequest {
			return llm.ExerciseRequest{
				Models:        []string{plan.Model},
				PromptFilters: plan.PromptFilters,
				Iterations:    iterations,
				SendPrompt:    modelbench.PipelinePromptSender(runtime.Pipeline, store, cfg.Agent.Name, pipeline.PresetBenchmarkControlSurface(), runtime.NewTurnWorkspace),
				SendWarmup:    modelbench.PipelineWarmupSender(runtime.Pipeline, store, cfg.Agent.Name, pipeline.PresetBenchmarkControlSurface(), runtime.NewTurnWorkspace),
				OnPromptHeader: func(totalPrompts int) {
					mu.Lock()
					defer mu.Unlock()
					renderPromptProgressHeader(totalPrompts)
					// Start the waiting line only here, after warm-up has printed its
					// own lines: a redraw racing those would fight for the same row.
					startExerciseActivityOnce(totalPrompts)
				},
				OnPrompt: func(o llm.PromptOutcome) {
					mu.Lock()
					defer mu.Unlock()
					renderPromptProgress(o)
					if persistErr != nil {
						return
					}
					// Buffer the scored row; flush in batches so the writer lock is held
					// briefly and infrequently (a long exercise must not starve a
					// concurrent daemon on the shared state.db). The final flush after
					// wg.Wait() persists the tail, including on cancellation.
					resultBuf = append(resultBuf, buildExerciseResultRow(runID, o))
					// Keep the host samples this row was measured under, so the run can be
					// judged on the conditions it actually ran in rather than assumed quiet.
					// A row the grader could not read the ledger for is scored on less
					// evidence than it should be. Kept so the run can say so once at the
					// end, rather than the row's own note being the only trace.
					if o.LedgerFault != "" {
						ledgerFaults = append(ledgerFaults, o.LedgerFault)
					}
					if o.ResourceStart != nil {
						resourceSnaps = append(resourceSnaps, *o.ResourceStart)
					}
					if o.ResourceEnd != nil {
						resourceSnaps = append(resourceSnaps, *o.ResourceEnd)
					}
					if shouldFlushExerciseBuf(len(resultBuf), time.Since(lastFlush)) {
						flushResultBuf()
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
		}
		runPlan := func(plan exerciseModelPlan) error {
			partial, err := llm.ExerciseModels(runCtx, buildReq(plan))
			if err != nil {
				return err
			}
			mu.Lock()
			report.Models = append(report.Models, partial.Models...)
			mu.Unlock()
			return nil
		}

		var localPlans, cloudPlans []exerciseModelPlan
		for _, plan := range plans {
			if llm.ExerciseModelIsLocal(exerciseCfg, plan.Model) {
				localPlans = append(localPlans, plan)
			} else {
				cloudPlans = append(cloudPlans, plan)
			}
		}

		if err := verifyExerciseServedModels(runCtx, cmd.OutOrStdout(), exerciseCfg, localPlans); err != nil {
			runStatus = "failed"
			runNotes = err.Error()
			return err
		}

		var wg sync.WaitGroup
		// Local lane: strictly one at a time.
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, plan := range localPlans {
				if runCtx.Err() != nil {
					return
				}
				if err := runPlan(plan); err != nil {
					recordErr(err)
					return
				}
			}
		}()
		// Cloud lane: up to cloudParallelism concurrently, overlapping the local lane.
		sem := make(chan struct{}, cloudParallelism)
		for _, plan := range cloudPlans {
			wg.Add(1)
			go func(plan exerciseModelPlan) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-runCtx.Done():
					return
				}
				defer func() { <-sem }()
				if runCtx.Err() != nil {
					return
				}
				if err := runPlan(plan); err != nil {
					recordErr(err)
				}
			}(plan)
		}
		wg.Wait()
		// Erase the waiting line before anything else prints, so the scorecard below
		// starts on a clean row.
		activeExerciseActivity.Stop()

		// Flush any rows still buffered (covers both normal completion and a
		// cancellation -- the scored tail must not be dropped).
		mu.Lock()
		flushResultBuf()
		snapshots := append([]hostresources.Snapshot(nil), resourceSnaps...)
		faults := append([]string(nil), ledgerFaults...)
		mu.Unlock()

		// Say so when the host was too busy for the numbers to mean anything. The
		// evidence was always collected per row; nothing read it, so a run taken at
		// 97% swap and load 43 reported an ordinary average and was compared against
		// quiet-host baselines afterwards.
		warnIfHostWasContended(snapshots)
		warnIfLedgerWasUnreadable(faults)
		// Once, after the table, naming where the detail went. Silent when nothing was logged.
		noteDivertedErrors(cmd.OutOrStdout(), loggedErrors(), core.ResolveDaemonLogFilePath(cfg.Server.LogDir))

		if firstErr != nil {
			// An abandoned run is CANCELED, never completed. That is the whole safety property:
			// only a completed run replaces the stored baseline, so an operator who stopped a
			// run on a framework fault must find the previous figures still standing. Sharing the
			// canceled branch is deliberate rather than lazy -- baseline_runs.status is
			// CHECK-constrained to running/completed/failed/canceled, and of those, canceled is
			// what actually happened: the operator chose to stop.
			if errors.Is(firstErr, context.Canceled) || errors.Is(firstErr, context.DeadlineExceeded) ||
				errors.Is(firstErr, llm.ErrBenchmarkAbandoned) {
				runStatus = "canceled"
			} else {
				runStatus = "failed"
			}
			runNotes = firstErr.Error()
			return fmt.Errorf("exercise: %w", firstErr)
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
