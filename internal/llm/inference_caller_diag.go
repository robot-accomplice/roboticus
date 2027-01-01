package llm

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// unknownCallerStackInterval bounds how often a terminal inference failure from
// an UNTAGGED caller dumps a goroutine stack. A background driver firing inference
// directly (observed in prod: ~600 failed inferences/hour from an unidentified
// subsystem, bypassing the pipeline logger) would otherwise flood the log; one
// actionable stack per interval is enough to identify it.
const unknownCallerStackInterval = 60 * time.Second

var (
	unknownCallerStackMu   sync.Mutex
	unknownCallerStackLast time.Time
)

// untaggedCaller is what an inference records when nothing tagged its driver. It
// is a stated value rather than an empty field so "no subsystem claimed this
// call" is an assertion in the record instead of a hole in it.
const untaggedCaller = "untagged"

// callerTag resolves the subsystem driving this inference, for BOTH the log and
// the durable event record.
//
// It exists because those two disagreed. On the 2026-08-10 KOP-96 (#330) turn the log
// carried llm_caller=draft_answer_judge while turn_diagnostic_events recorded
// only that the turn's route had collapsed through nine fallbacks -- so the
// durable record, which is what an RCA replays, could not name the driver at
// all. One resolver, used by both sinks, keeps them from drifting again.
func callerTag(ctx context.Context) string {
	if caller := core.LLMCallerFromCtx(ctx); strings.TrimSpace(caller) != "" {
		return caller
	}
	return untaggedCaller
}

// recordTerminalInferenceFailureCaller logs which subsystem drove a terminal
// inference failure (Rule 14). A tagged caller (core.WithLLMCaller) is named
// directly; an UNTAGGED caller gets a throttled trimmed goroutine stack so a
// background driver calling the LLM service outside the pipeline is identifiable
// from recorded state instead of guessed. This is the instrumentation the prod
// triage needed: the 6s-cadence failure storm logged with no preceding pipeline
// line, leaving the driver unnameable.
func recordTerminalInferenceFailureCaller(ctx context.Context, err error) {
	if caller := callerTag(ctx); caller != untaggedCaller {
		log.Warn().Str("llm_caller", caller).Err(err).Msg("inference failed (caller tagged)")
		return
	}

	now := time.Now()
	unknownCallerStackMu.Lock()
	due := unknownCallerStackLast.IsZero() || now.Sub(unknownCallerStackLast) >= unknownCallerStackInterval
	if due {
		unknownCallerStackLast = now
	}
	unknownCallerStackMu.Unlock()

	if !due {
		log.Warn().Str("llm_caller", "untagged").Err(err).Msg("inference failed (untagged caller; goroutine stack throttled)")
		return
	}
	buf := make([]byte, 8192)
	n := runtime.Stack(buf, false)
	log.Warn().Str("llm_caller", "untagged").Err(err).Str("goroutine_stack", string(buf[:n])).
		Msg("inference failed from an UNTAGGED caller; recording the goroutine stack to identify the background driver (Rule 14)")
}
