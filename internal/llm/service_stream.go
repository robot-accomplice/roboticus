// Code organization: part of package llm, split from service_complete.go (~500-line cap).

package llm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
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
	} else if _, ok := s.providers[sProv]; ok {
		streamPrimaryModel = sProv
		streamChain = append(streamChain, providerModel{sProv, sProv})
	} else if s.primary != "" {
		// Bare model name — route it through the configured primary provider.
		streamPrimaryModel = req.Model
		streamChain = append(streamChain, providerModel{s.primaryProviderName(), streamPrimaryModel})
	} else {
		// No configured route for this bare model: leave the chain empty (no
		// blind fanout across all registered providers). Stream returns a clean
		// no-providers-available error.
		streamPrimaryModel = req.Model
	}
	return s.appendFallbackChain(req, streamChain, streamPrimaryModel)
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

	// The spend ceiling applies to BOTH sinks. Stream is the interactive path, so gating only
	// Complete would have left the busiest spender uncapped while the cap read as enforced.
	if err := s.checkInferenceBudget(ctx, s.dailyInferenceBudget); err != nil {
		return closedStreamWithError(err)
	}

	streamChain := s.buildStreamChain(req)
	obs := InferenceObserverFromContext(ctx)

	var lastErr error
	for idx, pm := range streamChain {
		client, ok := s.providers[pm.provider]
		if !ok {
			continue
		}
		if err := s.checkAgencyCloudAllowed(ctx, client.provider, pm); err != nil {
			lastErr = err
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
		// KOP-201: the streamed path dispatches the same request to the same routes, so it needs
		// the same pre-dispatch refusal. Without it a turn that streams overflows the window and
		// is refused by the provider, which is the failure this guard exists to prevent.
		if err := s.guardContextCapacity(&streamReq, pm); err != nil {
			recordContextCapacityRefusal(obs, pm, err, idx < len(streamChain)-1)
			lastErr = err
			continue
		}

		start := time.Now()
		logAttemptSend(ctx, pm, streamReq)
		parentEventID := s.recordStreamAttemptStarted(ctx, obs, client, pm, streamReq)
		// Same turn priority as the complete path. A turn stream holds it until the stream ends.
		streamCtx, leave, yerr := s.priority.enter(ctx, client.provider.IsLocal)
		if yerr != nil {
			recordStreamAttemptFinished(obs, pm, start, parentEventID, nil, yerr)
			lastErr = yerr
			break
		}
		chunks, errs := client.Stream(streamCtx, &streamReq)

		firstChunk, preChunkErr, ok := awaitFirstStreamResult(streamCtx, chunks, errs)
		if preChunkErr != nil || !ok {
			leave()
		}
		preChunkErr = yieldedErr(streamCtx, preChunkErr)
		if errors.Is(preChunkErr, ErrYieldedToTurn) {
			recordStreamAttemptFinished(obs, pm, start, parentEventID, nil, preChunkErr)
			lastErr = preChunkErr
			break
		}
		if preChunkErr != nil {
			lastErr = preChunkErr
			recordStreamAttemptFinished(obs, pm, start, parentEventID, nil, preChunkErr)
			recordProviderAttemptFailure(cb, preChunkErr)
			log.Warn().Err(preChunkErr).Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("stream provider failed before content, trying next")
			continue
		}
		if !ok {
			lastErr = core.NewError(core.ErrLLM, fmt.Sprintf("provider %s stream closed without content", pm.provider))
			recordStreamAttemptFinished(obs, pm, start, parentEventID, nil, lastErr)
			recordProviderAttemptFailure(cb, lastErr)
			log.Warn().Err(lastErr).Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("stream provider closed before content, trying next")
			continue
		}

		// Wrap to track circuit breaker state.
		outChunks, outErrs := s.wrapStreamBreaker(streamCtx, prependStreamChunk(streamCtx, firstChunk, chunks), errs, cb, pm.provider,
			func(usage *Usage, err error) {
				leave()
				recordStreamAttemptFinished(obs, pm, start, parentEventID, usage, err)
			})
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

// closedStreamWithError returns an already-finished stream pair carrying err, for refusals that
// happen before any provider is contacted. Both channels are closed so a ranging consumer
// terminates instead of blocking forever on a stream that will never produce a chunk.
func closedStreamWithError(err error) (<-chan StreamChunk, <-chan error) {
	chunks := make(chan StreamChunk)
	errs := make(chan error, 1)
	close(chunks)
	errs <- err
	close(errs)
	return chunks, errs
}

// recordStreamAttemptStarted records a streamed model call the same way completeWithFallback records
// a completed one, including the exact wire body. Before this the stream path recorded nothing: on
// 2026-09-30 a 59-second streamed turn showed inference_attempts=0 and no final_model (v1.7.0 RCA).
// The body is prepared from a copy because prepareRequest mutates its request; client.Stream
// prepares its own.
func (s *Service) recordStreamAttemptStarted(ctx context.Context, obs InferenceObserver, client *Client, pm providerModel, req Request) string {
	if obs == nil {
		return ""
	}
	rec := req
	prepared, err := client.prepareRequest(&rec, true)
	if err != nil {
		prepared = &preparedRequest{}
	}
	return s.recordAttemptStarted(ctx, obs, pm, req, prepared)
}

// recordStreamAttemptFinished closes the attempt opened by recordStreamAttemptStarted. A failed
// attempt leaves the turn's final model unset; a successful one sets it, as the completed path does.
func recordStreamAttemptFinished(obs InferenceObserver, pm providerModel, start time.Time, parentEventID string, usage *Usage, err error) {
	if obs == nil {
		return
	}
	details := map[string]any{
		"provider":   pm.provider,
		"model":      pm.model,
		"latency_ms": time.Since(start).Milliseconds(),
		"stream":     true,
	}
	if usage != nil {
		details["tokens_in"] = usage.InputTokens
		details["tokens_out"] = usage.OutputTokens
	}
	if err != nil {
		details["error"] = err.Error()
		obs.RecordTimedEvent("model_attempt_finished", "error",
			"streamed inference attempt failed",
			"One model candidate failed while streaming.",
			start, parentEventID, details)
		return
	}
	obs.RecordTimedEvent("model_attempt_finished", "ok",
		"streamed inference attempt succeeded",
		"One model candidate streamed a response.",
		start, parentEventID, details)
	obs.SetSummaryField("final_model", pm.model)
	obs.SetSummaryField("final_provider", pm.provider)
}
