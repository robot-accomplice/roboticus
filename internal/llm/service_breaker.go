package llm

import (
	"context"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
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
