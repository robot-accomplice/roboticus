package listen

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/pipeline"
)

// Canceller signals the in-flight turn to stop, keyed by its id, and reports whether one was found to
// cancel. *inflight.TurnCanceller is the production implementation; the session depends only on this
// narrow seam (like Dispatcher) so barge-in is exercisable without a live pipeline.
type Canceller interface {
	Cancel(turnID string) bool
}

// inFlightTurn tracks the one turn the barge-in path currently has dispatched: its pre-minted id (the
// key the TurnCanceller cancels by) and a channel the dispatch goroutine closes when the run returns.
type inFlightTurn struct {
	turnID string
	done   chan struct{}
}

// finished reports whether the dispatched run has already returned.
func (t *inFlightTurn) finished() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

// dispatchWithBargeIn resolves the in-flight turn before starting a new one, in the recovered order.
// If a prior turn is still running it is cancelled and given a bounded window to quiesce; only once it
// has quiesced is the new turn dispatched. A cancel that does not quiesce is an incident: the session
// refuses to stack the next turn behind an unreaped one and drops the utterance until the stuck turn
// finally returns.
func (s *Session) dispatchWithBargeIn(parent context.Context, input pipeline.Input) error {
	if s.inFlight != nil {
		switch {
		case s.inFlight.finished():
			s.clearInFlight()
		case s.bargeInRefused:
			log.Warn().Str("platform", s.cfg.Platform).Str("turn", s.inFlight.turnID).
				Msg("listen barge-in: dropping utterance; a prior turn has not quiesced")
			return nil
		case !s.interruptInFlight():
			return nil
		}
	}
	input.TurnID = db.NewID()
	done := make(chan struct{})
	s.inFlight = &inFlightTurn{turnID: input.TurnID, done: done}
	s.dispatchWG.Add(1)
	go func() {
		defer s.dispatchWG.Done()
		if err := s.deps.Dispatch(parent, input); err != nil {
			log.Error().Err(err).Str("platform", s.cfg.Platform).Str("turn", input.TurnID).
				Msg("listen dispatch failed")
		}
		close(done)
	}()
	return nil
}

// interruptInFlight cancels the in-flight turn and waits for it to quiesce (the run to return after
// its cancel), in the strict order cancel -> wait. It reports true when the turn quiesced and the
// next may be dispatched, and false when the wait timed out: an incident, after which the session
// refuses further barge-in and surfaces the stuck turn rather than stacking behind it.
//
// The in-flight turn registers its run-cancel from INSIDE its own dispatch goroutine (the pipeline
// registers after stage 6), so a fast second utterance can reach here before that registration lands.
// A single best-effort Cancel would then find nothing, silently miss the turn, and block on its done
// until the quiesce deadline against a turn nothing ever cancelled. So the cancel is retried until it
// lands, the turn ends on its own, or the deadline fires - never dropping the interrupt merely because
// the target had not registered yet. The retry polls on a timer (cancelRetryInterval), so a target
// that is slow to register does not turn this into a CPU-pinning busy-spin on the TurnCanceller mutex.
func (s *Session) interruptInFlight() bool {
	turnID := s.inFlight.turnID
	deadline := time.After(s.quiesceTimeout())
	ticker := time.NewTicker(cancelRetryInterval)
	defer ticker.Stop()
	for !s.deps.Canceller.Cancel(turnID) {
		select {
		case <-s.inFlight.done:
			s.clearInFlight()
			return true
		case <-deadline:
			return s.refuseBargeIn(turnID)
		case <-ticker.C:
		}
	}
	select {
	case <-s.inFlight.done:
		s.clearInFlight()
		return true
	case <-deadline:
		return s.refuseBargeIn(turnID)
	}
}

// refuseBargeIn latches the refusal, surfaces the stuck turn, and reports false: the cancel did not
// quiesce within the deadline, so the session must not stack the next turn behind an unreaped one.
func (s *Session) refuseBargeIn(turnID string) bool {
	s.bargeInRefused = true
	log.Error().Str("platform", s.cfg.Platform).Str("turn", turnID).
		Msg("listen barge-in: the in-flight turn did not quiesce within the deadline; refusing further barge-in")
	if s.deps.OnBargeInRefused != nil {
		s.deps.OnBargeInRefused(turnID)
	}
	return false
}

// clearInFlight frees the in-flight slot and lifts any refusal latch: the prior turn has returned, so
// the next utterance may be dispatched normally.
func (s *Session) clearInFlight() {
	s.inFlight = nil
	s.bargeInRefused = false
}

// quiesceTimeout resolves the barge-in quiesce deadline: the configured value, or the shipped default.
func (s *Session) quiesceTimeout() time.Duration {
	if s.cfg.QuiesceTimeout > 0 {
		return s.cfg.QuiesceTimeout
	}
	return DefaultQuiesceTimeout
}
