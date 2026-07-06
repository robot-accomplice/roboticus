// Code organization: part of package llm — durable provider funding state.
//
// Funding-aware routing. The metascore selector and the fallback loop already
// avoid a credit-exhausted (402) provider in-session via the circuit breaker.
// What was missing is DURABILITY: the breaker's credit-tripped flag is in-memory,
// so a process restart forgets which providers are unfunded and re-pays the
// discovery call against every one of them. This module persists the set of
// credit-exhausted providers to runtime_settings (a single JSON key, rare short
// writes) so funding knowledge survives restarts, and clears it when a recovery
// probe succeeds or an operator resets the breaker. Paired with the breaker's
// CreditRecheckInterval, a topped-up account auto-heals without a manual reset.

package llm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// fundingStateSettingKey is the runtime_settings key holding the JSON map of
// credit-exhausted providers to their trip timestamps.
const fundingStateSettingKey = "provider_funding_state"

// SetFundingObserver registers a callback notified on credit-exhaustion
// transitions: paused=true when a provider is newly credit-exhausted, paused=
// false when it recovers (a top-up probe succeeded or an operator reset it). The
// daemon wires this to the operator-notification path so the user is told their
// provider was paused and how to restore it, and told when it is back. The
// observer fires only on genuine transitions and never for startup-restored
// state, so it does not spam on boot or on repeated skipped attempts.
func (s *Service) SetFundingObserver(fn func(provider string, paused bool)) {
	s.fundingObserver = fn
}

func (s *Service) fireFundingObserver(provider string, paused bool) {
	if s != nil && s.fundingObserver != nil {
		s.fundingObserver(provider, paused)
	}
}

// loadFundingState reads the persisted provider→trip-time map. A missing key is
// not an error (no provider has ever been credit-exhausted); it returns an empty
// map. The caller must hold fundingMu when doing a read-modify-write.
func (s *Service) loadFundingState(ctx context.Context) map[string]time.Time {
	if s == nil || s.store == nil {
		return map[string]time.Time{}
	}
	row := db.NewRouteQueries(s.store).GetRuntimeSetting(ctx, fundingStateSettingKey)
	var raw string
	if err := row.Scan(&raw); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Warn().Err(err).Msg("funding-state: read failed; treating as empty")
		}
		return map[string]time.Time{}
	}
	state := map[string]time.Time{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			log.Warn().Err(err).Msg("funding-state: corrupt JSON; treating as empty")
			return map[string]time.Time{}
		}
	}
	return state
}

// saveFundingState writes the provider→trip-time map. The caller must hold
// fundingMu. The write is a single short upsert (db-contention discipline).
func (s *Service) saveFundingState(ctx context.Context, state map[string]time.Time) {
	if s == nil || s.store == nil {
		return
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		log.Warn().Err(err).Msg("funding-state: encode failed; not persisted")
		return
	}
	if err := db.NewRouteQueries(s.store).UpsertRuntimeSetting(ctx, fundingStateSettingKey, string(encoded)); err != nil {
		log.Warn().Err(err).Msg("funding-state: write failed; not persisted")
	}
}

// restoreFundingState marks each persisted credit-exhausted provider's breaker
// credit-tripped at startup, preserving the original trip time so the recovery-
// probe interval continues across restarts. Called once from NewService.
func (s *Service) restoreFundingState() {
	if s == nil || s.store == nil || s.breakers == nil {
		return
	}
	state := s.loadFundingState(context.Background())
	for provider, trippedAt := range state {
		if _, known := s.providers[provider]; !known {
			continue // provider no longer configured; drop on next write
		}
		s.breakers.Get(provider).RestoreCreditTripped(trippedAt)
		log.Info().Str("provider", provider).Time("tripped_at", trippedAt).
			Msg("funding-state: restored credit-exhausted provider from durable state — routing will avoid it until a recovery probe succeeds")
	}
}

// persistFundingTrip records that a provider just credit-exhausted, on the
// background worker so the inference path is not blocked by the write. Idempotent
// per trip: the timestamp is only stamped when the provider is newly recorded so
// the recheck interval is anchored to the first trip, not refreshed on every
// subsequent skipped attempt.
func (s *Service) persistFundingTrip(provider string) {
	if s == nil || s.store == nil || s.bgWorker == nil {
		return
	}
	s.bgWorker.Submit("persistFundingTrip", func(ctx context.Context) {
		s.fundingMu.Lock()
		defer s.fundingMu.Unlock()
		state := s.loadFundingState(ctx)
		if _, already := state[provider]; already {
			return
		}
		state[provider] = time.Now()
		s.saveFundingState(ctx, state)
		log.Warn().Str("provider", provider).
			Msg("funding-state: persisted credit-exhausted provider — routing will avoid it across restarts until topped up")
		s.fireFundingObserver(provider, true)
	})
}

// clearFundingProviderLocked removes provider from durable funding state and fires
// the recovery observer. Caller MUST hold fundingMu. Returns true if a record was
// removed. Shared by the async (recovery-probe) and synchronous (operator reset)
// clear paths so both agree on the write + observer semantics.
func (s *Service) clearFundingProviderLocked(ctx context.Context, provider string) bool {
	state := s.loadFundingState(ctx)
	if _, present := state[provider]; !present {
		return false
	}
	delete(state, provider)
	s.saveFundingState(ctx, state)
	log.Info().Str("provider", provider).
		Msg("funding-state: cleared — provider funded again, routing restored")
	s.fireFundingObserver(provider, false)
	return true
}

// clearFundingTrip removes a provider from durable funding state on the background
// worker — the recovery-probe success path, which must not block the inference hot
// path. Silently a no-op when no background worker is wired.
func (s *Service) clearFundingTrip(provider string) {
	if s == nil || s.store == nil || s.bgWorker == nil {
		return
	}
	s.bgWorker.Submit("clearFundingTrip", func(ctx context.Context) {
		s.fundingMu.Lock()
		defer s.fundingMu.Unlock()
		s.clearFundingProviderLocked(ctx, provider)
	})
}

// clearFundingTripSync removes a provider from durable funding state synchronously.
// The operator reset path uses this: a deliberate, cold-path "I've topped this up"
// action that must take effect immediately and reliably, without depending on a
// background worker (the async path silently no-ops when bgWorker is nil, which is
// how an operator `circuit reset` failed to clear the durable trip and the provider
// re-tripped on restart).
func (s *Service) clearFundingTripSync(provider string) {
	if s == nil || s.store == nil {
		return
	}
	s.fundingMu.Lock()
	defer s.fundingMu.Unlock()
	s.clearFundingProviderLocked(context.Background(), provider)
}

// clearAllFundingSync drops every durable credit-trip synchronously — the operator
// "reset all" all-clear.
func (s *Service) clearAllFundingSync() {
	if s == nil || s.store == nil {
		return
	}
	s.fundingMu.Lock()
	defer s.fundingMu.Unlock()
	state := s.loadFundingState(context.Background())
	if len(state) == 0 {
		return
	}
	for provider := range state {
		s.fireFundingObserver(provider, false)
	}
	s.saveFundingState(context.Background(), map[string]time.Time{})
	log.Info().Int("cleared", len(state)).
		Msg("funding-state: all credit-trips cleared by operator reset-all")
}
