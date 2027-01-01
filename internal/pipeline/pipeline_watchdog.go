// Code organization: part of package pipeline, split from pipeline.go (~500-line cap).
package pipeline

import (
	"context"
	"time"

	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// stageLivenessThreshold is the minimum stage duration before the
// watchdog starts logging "stage X has been running for Y" warnings.
// Set generously: most stages complete in milliseconds, but
// stage_inference legitimately takes 30s+ for cold-start LLM loads
// (especially Ollama 32B-class models). A 20s threshold catches real
// hangs without spamming on legitimate slow stages — the first probe
// fires at 20s, the second at 30s, etc.
const stageLivenessThreshold = 20 * time.Second

// stageLivenessProbeInterval is how often the watchdog checks the
// in-flight stage. Short enough that operators see updates roughly
// every 10s during a hang; long enough that the watchdog adds no
// observable load on healthy runs (which complete sub-second).
const stageLivenessProbeInterval = 10 * time.Second

// runStageWatchdog logs a warning when a single pipeline stage runs
// longer than stageLivenessThreshold. Exits when done is closed
// (set up by Pipeline.Run via defer) or when the pipeline context
// is cancelled.
//
// The function is intentionally simple: it does not attempt to
// interrupt the stage. Operators get loud signal; the surrounding
// timeout / context-cancel infrastructure handles the actual
// recovery. This keeps the watchdog out of the hot path and out of
// the recovery decisions (which are already nuanced — a cold-start
// LLM is "slow" but not "stuck").
func (p *Pipeline) runStageWatchdog(ctx context.Context, pc *pipelineContext, done <-chan struct{}) {
	if pc == nil || pc.tr == nil {
		return
	}
	tr := pc.tr
	dr := pc.dr
	ticker := time.NewTicker(stageLivenessProbeInterval)
	defer ticker.Stop()

	// Track the previous span so we don't re-log the same warning
	// every probe. We log the FIRST time a stage exceeds the
	// threshold, then again every probe interval thereafter — that
	// gives operators a fresh "still hung" signal without blasting
	// duplicates.
	var lastLoggedSpan string
	var lastLogTime time.Time

	// probe runs one liveness check. Run immediately on entry (so a stage that is
	// ALREADY past threshold — e.g. a watchdog started during a slow stage — is
	// caught without waiting a full probe interval) and on every ticker fire.
	probe := func() {
		cs := tr.CurrentSpan()
		if cs.Name == "" {
			lastLoggedSpan = ""
			return
		}
		if cs.Duration < stageLivenessThreshold {
			return
		}
		// A turn waiting on an operator approval is not stalled, and saying so is wrong three
		// times over: it records error-level stage_liveness_warning events for work the framework
		// is not doing, it writes turn diagnostics on every probe, and it sends the user a
		// "still working" message while the thing being waited on is the user. Observed on loyd
		// 2026-11-20: one send_email approval produced eight warnings, eight writes and one
		// filler message in 140s. The wait is bounded by the approval timeout, which is the
		// guard that belongs here.
		if pc.humanWait.Waiting() {
			return
		}
		// Log on first detection OR after another probe
		// interval has elapsed. Prevents both spam (every
		// probe) and silence (only on transitions).
		if cs.Name != lastLoggedSpan || time.Since(lastLogTime) >= stageLivenessProbeInterval {
			live := turndiag.LivenessSnapshot{
				Scope:    "stage",
				Phase:    "orchestration_wait",
				Message:  "pipeline stage exceeded the liveness threshold",
				Severity: "error",
				Details: map[string]any{
					"stage":          cs.Name,
					"running_for_ms": cs.Duration.Milliseconds(),
				},
			}
			if dr != nil {
				live = dr.LivenessSnapshot(cs.Name, cs.Duration)
			}
			runningFor := livenessRunningFor(live, cs.Duration)
			if runningFor < stageLivenessThreshold {
				return
			}
			// Proactive user-facing inform (feedback_failure_ux_inform_not_giveup):
			// the same threshold crossing that signals operators now tells the USER
			// the turn is still working (cold-start aware), once per turn. Fired
			// before the operator log so a slow-but-not-failed turn is never silent
			// to the user until it completes or times out.
			p.slowPathInform(ctx, pc, live)
			logStageLiveness(&log.Logger, pc.turnID, cs.Name, live, runningFor)
			if dr != nil {
				dr.RecordEvent("stage_liveness_warning", "error",
					live.Message,
					"The system detected that this turn is stalled and recorded where the delay is happening.",
					live.Details,
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
			lastLoggedSpan = cs.Name
			lastLogTime = time.Now()
		}
	}

	probe()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			probe()
		}
	}
}

func livenessRunningFor(live turndiag.LivenessSnapshot, fallback time.Duration) time.Duration {
	if live.Details == nil {
		return fallback
	}
	switch v := live.Details["running_for_ms"].(type) {
	case int:
		return time.Duration(v) * time.Millisecond
	case int64:
		return time.Duration(v) * time.Millisecond
	case float64:
		return time.Duration(v) * time.Millisecond
	default:
		return fallback
	}
}

// dashNotify publishes a typed event to the dashboard if a notifier is configured.
func (p *Pipeline) dashNotify(eventType string, data any) {
	if p.dashboard != nil {
		p.dashboard.PublishEvent(eventType, data)
	}
}

// logStageLiveness writes the operator line for a stalled stage. It names the turn: the slot is shared
// (a cron turn and a user turn can wait on the same local model), and without turn_id the line
// "waiting on a later model call in the same turn" was attributed to the wrong turn during the
// 2026-09-30 RCA. The logger is a parameter so the line can be asserted without the 20s threshold.
func logStageLiveness(logger *zerolog.Logger, turnID, stage string, live turndiag.LivenessSnapshot, runningFor time.Duration) {
	provider, _ := live.Details["provider"].(string)
	model, _ := live.Details["model"].(string)
	modelCallPurpose, _ := live.Details["model_call_purpose"].(string)
	retryKind, _ := live.Details["retry_kind"].(string)
	llmRoute := model
	if provider != "" && model != "" {
		llmRoute = provider + "/" + model
	}
	if llmRoute == "" {
		llmRoute = "unknown"
	}
	ev := logger.Warn().
		Str("turn_id", turnID).
		Str("stage", stage)
	if stageID := trace.StageDecimalID(stage); stageID != "" {
		ev = ev.Str("stage_id", stageID)
	}
	ev.
		Str("scope", live.Scope).
		Str("phase", live.Phase).
		Str("llm", llmRoute).
		Str("provider", provider).
		Str("model", model).
		Str("model_call_purpose", modelCallPurpose).
		Str("retry_kind", retryKind).
		Dur("running_for", runningFor).
		Msg(live.Message)
}
