package llm

import (
	"context"
	"runtime"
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

// recordTerminalInferenceFailureCaller logs which subsystem drove a terminal
// inference failure (Rule 14). A tagged caller (core.WithLLMCaller) is named
// directly; an UNTAGGED caller gets a throttled trimmed goroutine stack so a
// background driver calling the LLM service outside the pipeline is identifiable
// from recorded state instead of guessed. This is the instrumentation the prod
// triage needed: the 6s-cadence failure storm logged with no preceding pipeline
// line, leaving the driver unnameable.
func recordTerminalInferenceFailureCaller(ctx context.Context, err error) {
	if caller := core.LLMCallerFromCtx(ctx); caller != "" {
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
		Msg("inference failed from an UNTAGGED caller — recording the goroutine stack to identify the background driver (Rule 14)")
}
