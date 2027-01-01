package llm

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// wrapStreamBreaker wraps a stream to record circuit breaker state.
// It owns the original errs channel and returns a new one to prevent data races.
//
// onDone (may be nil) runs once when the stream ends, BEFORE the channels close, with the last usage
// the provider reported and the terminal error (nil on a clean end, ctx.Err() on cancellation). A
// caller that drains the stream can therefore read whatever onDone recorded.
func (s *Service) wrapStreamBreaker(ctx context.Context, in <-chan StreamChunk, errs <-chan error, cb *CircuitBreaker, provider string, onDone func(usage *Usage, err error)) (<-chan StreamChunk, <-chan error) {
	out := make(chan StreamChunk, 32)
	outErrs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(outErrs)
		var usage *Usage
		var finalErr error
		defer func() {
			if onDone != nil {
				onDone(usage, finalErr)
			}
		}()
		gotChunk := false

		for chunk := range core.OrDone(ctx.Done(), in) {
			if !gotChunk {
				cb.RecordSuccess()
				gotChunk = true
			}
			if chunk.Usage != nil {
				usage = chunk.Usage
			}
			select {
			case out <- chunk:
			case <-ctx.Done():
				finalErr = ctx.Err()
				return
			}
		}
		if ctx.Err() != nil {
			finalErr = ctx.Err()
		}

		// Drain the original error channel (single reader).
		select {
		case err := <-errs:
			if err != nil {
				if !gotChunk {
					cb.RecordFailure()
				}
				log.Warn().Err(err).Str("provider", provider).Msg("stream failed")
				finalErr = err
				outErrs <- err
			}
		default:
		}
	}()
	return out, outErrs
}

// breakerSkipError returns a non-nil error (and records the observer fallback
// event) when the provider's circuit breaker is open, so the caller can skip the
// candidate and try the next one. Returns nil when the breaker permits the call.
//
// soleLocalRoute is true when this is the only candidate in the chain AND it is a
// local provider. A circuit breaker exists to fail OVER to an alternative; a sole
// local route has none. recordFailedAttempt already exempts local load/deadline
// timeouts from tripping the breaker, but other non-health-signal errors (e.g. a
// caller cancellation) can still open it — and on a sole local route any open state
// has no failover to offer, so blocking just converts a transient/slow local into a
// total outage. So an ordinary open state must not BLOCK the only model. Credit
// exhaustion (402) and the operator force-open kill-switch are explicit decisions
// and still block.
func breakerSkipError(ctx context.Context, cb *CircuitBreaker, pm providerModel, soleLocalRoute bool) error {
	if cb.Allow() {
		return nil
	}
	if soleLocalRoute && !cb.IsCreditTripped() && !cb.IsForcedOpen() {
		if obs := inferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("breaker_bypassed_sole_local", "warning",
				"circuit breaker bypassed: sole local provider has no fallback",
				"The only available model's circuit breaker was open after recent slow or failed turns, but since there is no other model to fall back to, the system tried it anyway instead of refusing outright.",
				map[string]any{"provider": pm.provider, "model": pm.model},
			)
		}
		return nil
	}
	reasonCode := "provider_circuit_open"
	var lastErr error
	if cb.IsCreditTripped() {
		lastErr = core.NewError(core.ErrCreditExhausted, fmt.Sprintf("provider %s circuit breaker open due to credit exhaustion", pm.provider))
		reasonCode = "provider_credit_exhausted"
	} else if cb.IsForcedOpen() {
		lastErr = core.NewError(core.ErrLLM, fmt.Sprintf("provider %s circuit breaker force-opened", pm.provider))
	} else {
		lastErr = core.NewError(core.ErrLLM, fmt.Sprintf("provider %s circuit breaker open", pm.provider))
	}
	log.Warn().Str("provider", pm.provider).Msg("circuit breaker open, trying next")
	// Record the skip as a fallback so terminal-failure presentation can name
	// the real cause (a capable provider was unavailable) instead of a generic
	// "couldn't get a confident answer". Without this, a breaker-open skip was
	// invisible to the failure presenter.
	if obs := inferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("fallback_triggered", "error",
			"fallback triggered: provider circuit breaker open",
			"A model provider was skipped because its circuit breaker was open after recent failures, so the system tried another model.",
			map[string]any{"provider": pm.provider, "model": pm.model, "reason_code": reasonCode},
		)
	}
	return lastErr
}
