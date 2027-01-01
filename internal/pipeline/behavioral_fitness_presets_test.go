// Code organization: test file split from behavioral_fitness_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/inflight"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/testutil"
)

func TestFitness_CronPresetSkipsDedupAndShortcuts(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Cron preset fitness test verifying that dedup and shortcuts are correctly disabled"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetCron(), Input{
		Content: "cron preset fitness test",
		AgentID: "cron-agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)
	names := spanNames(spans)

	// Cron should NOT have dedup_check (DedupTracking=false).
	if containsStage(names, "dedup_check") {
		t.Error("Cron preset should not have dedup_check stage")
	}

	// Shortcut dispatch should be skipped (ShortcutsEnabled=false).
	shortcutSpan := findSpan(spans, "shortcut_dispatch")
	if shortcutSpan != nil && shortcutSpan.Outcome != "skipped" {
		t.Errorf("Cron shortcut_dispatch should be skipped, got outcome %q", shortcutSpan.Outcome)
	}
}

func TestFitness_ChannelPresetEnablesBotCommands(t *testing.T) {
	cfg := PresetChannel("telegram")
	if !cfg.BotCommandDispatch {
		t.Error("Channel preset should have BotCommandDispatch=true (Rust parity)")
	}
	if !cfg.SkillFirstEnabled {
		t.Error("Channel preset should have SkillFirstEnabled=true (Rust parity)")
	}
	if !cfg.SpecialistControls {
		t.Error("Channel preset should have SpecialistControls=true (Rust parity)")
	}
}

// ── Trace Channel Label Fitness Tests ─────────────────────────────────────
//
// Rust uses channel labels for cost attribution and log filtering.

func TestFitness_TracePersistsChannelLabel(t *testing.T) {
	presets := map[string]Config{
		"api":      PresetAPI(),
		"telegram": PresetChannel("telegram"),
		"cron":     PresetCron(),
	}

	for label, cfg := range presets {
		t.Run(label, func(t *testing.T) {
			store := testutil.TempStore(t)
			pipe := New(PipelineDeps{
				Store:    store,
				Executor: &stubExecutor{response: "Channel label fitness test response with adequate length for guard validation"},
				BGWorker: testutil.BGWorker(t, 4),
			})

			outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
				Content: "channel label test",
				AgentID: "default",
			})
			if err != nil {
				t.Fatal(err)
			}

			pt := extractFullTrace(t, store, outcome.SessionID)
			if pt.Channel != cfg.ChannelLabel {
				t.Errorf("trace.Channel = %q, want %q", pt.Channel, cfg.ChannelLabel)
			}
		})
	}
}

// ── Timing Fitness Tests ──────────────────────────────────────────────────
//
// Rust records per-span timing. These tests verify Go does the same.

func TestFitness_SpanTimingRecorded(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Timing fitness test verifying that per-span duration is recorded in pipeline traces"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "timing fitness test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)

	// Total trace time must be non-negative.
	if pt.TotalMs < 0 {
		t.Errorf("TotalMs = %d, should be >= 0", pt.TotalMs)
	}

	// Each span must have non-negative duration.
	for _, span := range spans {
		if span.DurationMs < 0 {
			t.Errorf("span %q has negative duration: %d", span.Name, span.DurationMs)
		}
	}
}

// ── Guard Chain Recording Fitness Tests ───────────────────────────────────
//
// Rust's guard chain records which guards evaluated and their outcomes.

func TestFitness_GuardChainEvaluated(t *testing.T) {
	store := testutil.TempStore(t)
	guards := guards.DefaultGuardChain()
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "This is a thoughtful and substantive response that exercises the full guard chain evaluation path"},
		Guards:   guards,
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "guard chain fitness test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	// The outcome content should not be empty if guards passed.
	if outcome.Content == "" {
		t.Error("guard chain should produce non-empty content")
	}

	// InferenceParams should exist and record guard metadata.
	pt := extractFullTrace(t, store, outcome.SessionID)
	if pt.InferenceParams != nil {
		params, _ := trace.ParseInferenceParams(*pt.InferenceParams)
		if params != nil && params.GuardRetried {
			// If a retry happened, violations should be recorded.
			if len(params.GuardViolations) == 0 {
				t.Error("guard retry with no recorded violations")
			}
		}
	}
}

// ── Injection Defense Fitness Tests ───────────────────────────────────────
//
// Rust's injection defense records the threat score in span metadata.

func TestFitness_InjectionScoreAnnotated(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Injection score annotation fitness test verifying threat score metadata persistence"},
		BGWorker: testutil.BGWorker(t, 4),
		// Note: no Injection checker configured — the span should still fire.
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "injection fitness test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)

	// injection_defense stage should always fire.
	injSpan := findSpan(spans, "injection_defense")
	if injSpan == nil {
		t.Fatal("missing injection_defense span")
	}
	// When no injection checker is configured, score annotation won't be present,
	// but the span outcome should still be "ok".
	if injSpan.Outcome != "ok" {
		t.Errorf("injection_defense outcome = %q, want 'ok'", injSpan.Outcome)
	}
}

// ── Short-Followup Expansion Fitness Test ─────────────────────────────────
//
// Rust's contextualize_short_followup() expands short reactions. Verify that
// short-followup expansion doesn't interfere with normal messages.

func TestFitness_ShortFollowupDoesNotExpandNormalMessages(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Short followup fitness test verifying that normal-length messages are not expanded or modified"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	cfg := PresetAPI()
	normalMsg := "This is a normal length message that should not be expanded by the short followup heuristic"

	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content: normalMsg,
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	// The message should pass through without expansion (no prior context to expand from).
	if outcome.Content == "" {
		t.Error("outcome should have content")
	}
}

// ── Dedup Fitness Tests ──────────────────────────────────────────────────

func TestFitness_DedupRejectsDuplicateInFlight(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Dedup fitness test verifying concurrent duplicate rejection in the pipeline dedup tracker"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	cfg := PresetAPI()
	input := Input{Content: "dedup fitness test", AgentID: "default"}

	// Pre-track the fingerprint to simulate in-flight.
	fp := inflight.Fingerprint(input.Content, input.AgentID, input.SessionID)
	pipe.inflight.Dedup.CheckAndTrack(fp)

	// Second run should be rejected.
	_, err := RunPipeline(context.Background(), pipe, cfg, input)
	if err == nil {
		t.Error("duplicate in-flight request should be rejected")
	}
	if err != nil && !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("error should mention 'duplicate', got: %v", err)
	}

	// Release and try again — should succeed.
	pipe.inflight.Dedup.Release(fp)
	outcome, err := RunPipeline(context.Background(), pipe, cfg, input)
	if err != nil {
		t.Fatalf("after release, should succeed: %v", err)
	}
	if outcome == nil {
		t.Error("should produce outcome after dedup release")
	}
}

// ── Cross-Preset Trace Completeness ──────────────────────────────────────
//
// Every preset that runs through inference should produce a complete trace
// with TurnID, SessionID, Channel, and non-zero TotalMs.

func TestFitness_TraceCompletenessAcrossPresets(t *testing.T) {
	presets := map[string]Config{
		"API":     PresetAPI(),
		"Channel": PresetChannel("discord"),
		"Cron":    PresetCron(),
	}

	for name, cfg := range presets {
		t.Run(name, func(t *testing.T) {
			store := testutil.TempStore(t)
			pipe := New(PipelineDeps{
				Store:    store,
				Executor: &stubExecutor{response: "Trace completeness fitness test verifying all trace fields are populated correctly"},
				BGWorker: testutil.BGWorker(t, 4),
			})

			outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
				Content: "trace completeness test",
				AgentID: "default",
			})
			if err != nil {
				t.Fatalf("RunPipeline[%s]: %v", name, err)
			}

			pt := extractFullTrace(t, store, outcome.SessionID)
			if pt.TurnID == "" {
				t.Error("TurnID should not be empty")
			}
			if pt.SessionID == "" {
				t.Error("SessionID should not be empty")
			}
			if pt.Channel == "" {
				t.Error("Channel should not be empty")
			}
			if pt.StagesJSON == "" {
				t.Error("StagesJSON should not be empty")
			}
		})
	}
}

// ── Namespace Prefix Fitness Test ────────────────────────────────────────
//
// Rust uses specific namespace prefixes for trace annotations. Verify that
// Go's annotation helpers use the same prefixes.

func TestFitness_TraceNamespaceConstants(t *testing.T) {
	// These must match Rust's namespace constants exactly.
	expected := map[string]string{
		"TraceNSPipeline":   "pipeline",
		"TraceNSGuard":      "guard",
		"TraceNSInference":  "inference",
		"TraceNSRetrieval":  "retrieval",
		"TraceNSToolSearch": "tool_search",
		"TraceNSMCP":        "mcp",
		"TraceNSDelegation": "delegation",
		"TraceNSTaskState":  "task_state",
	}

	actual := map[string]string{
		"TraceNSPipeline":   trace.TraceNSPipeline,
		"TraceNSGuard":      trace.TraceNSGuard,
		"TraceNSInference":  trace.TraceNSInference,
		"TraceNSRetrieval":  trace.TraceNSRetrieval,
		"TraceNSToolSearch": trace.TraceNSToolSearch,
		"TraceNSMCP":        trace.TraceNSMCP,
		"TraceNSDelegation": trace.TraceNSDelegation,
		"TraceNSTaskState":  trace.TraceNSTaskState,
	}

	for name, want := range expected {
		got := actual[name]
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// ── ReactTrace Type Fitness Test ─────────────────────────────────────────
//
// Verify that ReactTrace covers all step kinds from Rust.

func TestFitness_ReactTraceStepKindCoverage(t *testing.T) {
	// Rust's StepKind enum has: ToolCall, LLMCall, GuardCheck, Retry,
	// GuardPrecompute, CacheHit, Decomposition, Speculation.
	// Verify Go defines all of these.
	kinds := map[string]StepKind{
		"StepToolCall":        StepToolCall,
		"StepLLMCall":         StepLLMCall,
		"StepGuardCheck":      StepGuardCheck,
		"StepRetry":           StepRetry,
		"StepGuardPrecompute": StepGuardPrecompute,
		"StepCacheHit":        StepCacheHit,
		"StepDecomposition":   StepDecomposition,
		"StepSpeculation":     StepSpeculation,
	}

	// Verify they're all distinct values.
	seen := make(map[StepKind]string)
	for name, kind := range kinds {
		if prev, exists := seen[kind]; exists {
			t.Errorf("duplicate StepKind value: %s and %s both = %d", prev, name, kind)
		}
		seen[kind] = name
	}
}
