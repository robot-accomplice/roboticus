// Code organization: part of package llm, split from service_complete.go (~500-line cap).

package llm

import (
	"context"
	"errors"
	"fmt"
	"roboticus/internal/core"

	"github.com/rs/zerolog/log"
)

// buildStreamChain assembles the provider/model fallback chain for a streaming
// request using the same cascade as completeWithFallback (without confidence
// escalation), de-duplicating fallbacks and applying the interactive-latency
// filter. Behavior-preserving extraction from Service.Stream.
func (s *Service) buildStreamChain(req *Request) []providerModel {
	var streamChain []providerModel
	var streamPrimaryModel string

	sProv, sModel := splitModelSpec(req.Model)
	if sModel != "" {
		streamPrimaryModel = sModel
		streamChain = append(streamChain, providerModel{sProv, sModel})
	} else {
		if _, ok := s.providers[sProv]; ok {
			streamPrimaryModel = sProv
			streamChain = append(streamChain, providerModel{sProv, sProv})
		} else {
			streamPrimaryModel = req.Model
			for name := range s.providers {
				streamChain = append(streamChain, providerModel{name, streamPrimaryModel})
			}
		}
	}
	for _, fb := range s.fallbacks {
		fbProv, fbModel := splitModelSpec(fb)
		if fbModel == "" {
			if _, ok := s.providers[fbProv]; ok {
				fbModel = streamPrimaryModel
			} else {
				continue
			}
		}
		dup := false
		for _, ex := range streamChain {
			if ex.provider == fbProv && ex.model == fbModel {
				dup = true
				break
			}
		}
		if !dup {
			streamChain = append(streamChain, providerModel{fbProv, fbModel})
		}
	}
	streamChain = s.filterInteractiveFallbackChain(req, streamChain)
	if len(streamChain) == 0 {
		for name := range s.providers {
			streamChain = append(streamChain, providerModel{name, req.Model})
		}
	}
	return streamChain
}

// Stream sends a streaming request through the pipeline. Returns chunk and
// error channels. The chunk channel closes when streaming completes.
func (s *Service) Stream(ctx context.Context, req *Request) (<-chan StreamChunk, <-chan error) {
	req.Stream = true
	if core.NoEscalateFromCtx(ctx) {
		req.NoEscalate = true
	}

	// Empty-message drop (SYS-01-008 message-history analogue) — same
	// rationale as Service.Complete. Apply here so the streaming
	// dispatch path gets the guard too.
	req.Messages = dropEmptyMessages(req.Messages, "Service.Stream")

	// Route if needed.
	if req.Model == "" {
		target := s.router.Select(req)
		annotateRoutingDecision(ctx, s, req, target)
		req.Model = ModelSpecForTarget(target)
		s.recordModelSelectionFromRequest(ctx, req, req.Model, "routed")
	}
	// Fall back to configured primary if routing didn't produce a model.
	if req.Model == "" && s.primary != "" {
		req.Model = s.primary
	}

	streamChain := s.buildStreamChain(req)

	var lastErr error
	for _, pm := range streamChain {
		client, ok := s.providers[pm.provider]
		if !ok {
			continue
		}

		cb := s.breakers.Get(pm.provider)
		if !cb.Allow() {
			continue
		}

		// Set the correct model for this provider.
		streamReq := *req
		streamReq.Model = pm.model
		if streamReq.ModelCallTimeout <= 0 {
			streamReq.ModelCallTimeout = core.ModelCallTimeoutFromCtx(ctx)
		}
		chunks, errs := client.Stream(ctx, &streamReq)

		firstChunk, preChunkErr, ok := awaitFirstStreamResult(ctx, chunks, errs)
		if preChunkErr != nil {
			lastErr = preChunkErr
			recordProviderAttemptFailure(cb, preChunkErr)
			log.Warn().Err(preChunkErr).Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("stream provider failed before content, trying next")
			continue
		}
		if !ok {
			lastErr = core.NewError(core.ErrLLM, fmt.Sprintf("provider %s stream closed without content", pm.provider))
			recordProviderAttemptFailure(cb, lastErr)
			log.Warn().Err(lastErr).Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("stream provider closed before content, trying next")
			continue
		}

		// Wrap to track circuit breaker state.
		outChunks, outErrs := s.wrapStreamBreaker(ctx, prependStreamChunk(ctx, firstChunk, chunks), errs, cb, pm.provider)
		return outChunks, outErrs
	}

	if lastErr != nil {
		return streamErrorResult(lastErr)
	}

	// No providers available.
	return streamErrorResult(core.NewError(core.ErrLLM, "no providers available for streaming"))
}

// streamErrorResult returns closed stream channels carrying a single terminal
// error, used when no provider could begin streaming. Behavior-preserving
// extraction from Service.Stream.
func streamErrorResult(err error) (<-chan StreamChunk, <-chan error) {
	chunks := make(chan StreamChunk)
	errs := make(chan error, 1)
	close(chunks)
	errs <- err
	close(errs)
	return chunks, errs
}

func awaitFirstStreamResult(ctx context.Context, chunks <-chan StreamChunk, errs <-chan error) (StreamChunk, error, bool) {
	for {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				select {
				case err, ok := <-errs:
					if ok && err != nil {
						return StreamChunk{}, err, false
					}
				default:
				}
				return StreamChunk{}, nil, false
			}
			return chunk, nil, true
		case err, ok := <-errs:
			if ok && err != nil {
				return StreamChunk{}, err, false
			}
			if !ok {
				errs = nil
			}
		case <-ctx.Done():
			return StreamChunk{}, ctx.Err(), false
		}
		if errs == nil {
			select {
			case chunk, ok := <-chunks:
				if !ok {
					return StreamChunk{}, nil, false
				}
				return chunk, nil, true
			case <-ctx.Done():
				return StreamChunk{}, ctx.Err(), false
			}
		}
	}
}

func prependStreamChunk(ctx context.Context, first StreamChunk, rest <-chan StreamChunk) <-chan StreamChunk {
	out := make(chan StreamChunk, 32)
	go func() {
		defer close(out)
		select {
		case out <- first:
		case <-ctx.Done():
			return
		}
		for chunk := range core.OrDone(ctx.Done(), rest) {
			select {
			case out <- chunk:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

func recordProviderAttemptFailure(cb *CircuitBreaker, err error) {
	if cb == nil || err == nil {
		return
	}
	if errors.Is(err, core.ErrCreditExhausted) {
		cb.RecordCreditError()
		return
	}
	cb.RecordFailure()
}

// IntentQuality returns the intent-class quality tracker for external access.
