// Code organization: part of package llm. It owns the priority of a user turn over background
// inference on a local route.
package llm

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// ErrYieldedToTurn is the error of a background inference call that a user turn displaced: refused
// before it was sent, or cancelled in flight when the turn's own call started.
var ErrYieldedToTurn = errors.New("background inference yielded to a user turn on the local model")

// turnPriority makes background inference on a LOCAL route yield to the user's turn.
//
// A local model serves one request at a time, so a background call on it delays the turn by the
// length of that call. Recorded 2026-12-05 on the local instance: the mechanic workspace judge sent
// a 6-second classification to Strata every 6 seconds, during the Telegram turn
// "good morning, Duncan!", and Strata queued the turn's calls with them. A maintenance classifier
// has no claim on the model while the user waits.
//
// The caller tag decides the class. core.LLMCallerPipeline is the turn's own inference. Any other
// tag is a background caller: the off-pipeline LLM caller registry in ARCHITECTURE.md lists them,
// and each one tags itself. An untagged call is neither: it is not refused and does not preempt,
// because the tag is the only evidence of which side a call is on.
//
// Remote routes are not gated. A cloud provider serves calls in parallel, so a background call
// there costs the turn nothing.
type turnPriority struct {
	mu              sync.Mutex
	turns           int
	nextID          uint64
	background      map[uint64]context.CancelCauseFunc
	idleCooldown    time.Duration
	lastTurnEndedAt time.Time
	now             func() time.Time
}

func (tp *turnPriority) clock() time.Time {
	if tp.now != nil {
		return tp.now()
	}
	return time.Now()
}

// enter registers one attempt on a route and returns the context to send it with and the release
// func to call when the attempt ends. A turn attempt on a local route cancels every background
// attempt in flight and holds new ones off until it ends. A background attempt on a local route is
// refused with ErrYieldedToTurn while a turn attempt runs or during the post-turn idle cooldown.
func (tp *turnPriority) enter(ctx context.Context, local bool) (context.Context, func(), error) {
	if !local {
		return ctx, func() {}, nil
	}
	caller := core.LLMCallerFromCtx(ctx)
	switch {
	case caller == core.LLMCallerPipeline:
		tp.mu.Lock()
		tp.turns++
		displaced := len(tp.background)
		for id, cancel := range tp.background {
			cancel(ErrYieldedToTurn)
			delete(tp.background, id)
		}
		tp.mu.Unlock()
		if displaced > 0 {
			log.Info().Int("cancelled", displaced).Msg("turn priority: a user turn cancelled background inference on the local model")
		}
		var once sync.Once
		return ctx, func() {
			once.Do(func() {
				tp.mu.Lock()
				tp.turns--
				tp.lastTurnEndedAt = tp.clock()
				tp.mu.Unlock()
			})
		}, nil
	case caller != "":
		tp.mu.Lock()
		defer tp.mu.Unlock()
		if tp.turns > 0 {
			log.Info().Str("llm_caller", caller).Msg("turn priority: background inference refused while a user turn uses the local model")
			return ctx, func() {}, ErrYieldedToTurn
		}
		if tp.idleCooldown > 0 && !tp.lastTurnEndedAt.IsZero() {
			if rem := tp.idleCooldown - tp.clock().Sub(tp.lastTurnEndedAt); rem > 0 {
				log.Debug().Str("llm_caller", caller).Int("remaining_s", int(rem.Seconds())+1).Msg("turn priority: background inference deferred during local interactive cooldown")
				return ctx, func() {}, ErrYieldedToTurn
			}
		}
		if tp.background == nil {
			tp.background = make(map[uint64]context.CancelCauseFunc)
		}
		cctx, cancel := context.WithCancelCause(ctx)
		id := tp.nextID
		tp.nextID++
		tp.background[id] = cancel
		return cctx, func() {
			tp.mu.Lock()
			delete(tp.background, id)
			tp.mu.Unlock()
			cancel(nil)
		}, nil
	default:
		return ctx, func() {}, nil
	}
}

// yieldedErr reports the cause of a background attempt that a turn displaced, so the caller sees
// ErrYieldedToTurn rather than a bare context.Canceled.
func yieldedErr(ctx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(ctx), ErrYieldedToTurn) {
		return ErrYieldedToTurn
	}
	return err
}
