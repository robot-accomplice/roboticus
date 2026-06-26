// Code organization: part of package llm, split from circuit.go (~500-line cap).
// Holds BreakerRegistry — the per-provider registry of CircuitBreakers — separate
// from the single-breaker mechanism in circuit.go.
package llm

import "sync"

// BreakerRegistry manages per-provider circuit breakers.
type BreakerRegistry struct {
	mu       sync.RWMutex
	breakers map[string]*CircuitBreaker
	config   CircuitBreakerConfig
}

// NewBreakerRegistry creates a registry with shared config.
func NewBreakerRegistry(cfg CircuitBreakerConfig) *BreakerRegistry {
	return &BreakerRegistry{
		breakers: make(map[string]*CircuitBreaker),
		config:   cfg,
	}
}

// Get returns the breaker for a provider, creating one if needed.
func (r *BreakerRegistry) Get(providerName string) *CircuitBreaker {
	r.mu.RLock()
	if cb, ok := r.breakers[providerName]; ok {
		r.mu.RUnlock()
		return cb
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	// Double-check after acquiring write lock.
	if cb, ok := r.breakers[providerName]; ok {
		return cb
	}
	cb := NewCircuitBreaker(r.config)
	r.breakers[providerName] = cb
	return cb
}

// ResetProvider resets a specific provider's circuit breaker, clearing
// all state including credit-tripped and force-open flags.
func (r *BreakerRegistry) ResetProvider(providerName string) bool {
	r.mu.RLock()
	cb, ok := r.breakers[providerName]
	r.mu.RUnlock()
	if !ok {
		return false
	}
	cb.Reset()
	return true
}

// RecoverProviderOnHealth closes a provider's breaker in response to a verified
// health signal, without overriding an operator force-open or a credit trip
// (see CircuitBreaker.RecoverFromHealth). Uses Get so a not-yet-seen provider
// gets a fresh closed breaker rather than a missed recovery. Returns true when
// it actually cleared a tripped/failing breaker.
func (r *BreakerRegistry) RecoverProviderOnHealth(providerName string) bool {
	return r.Get(providerName).RecoverFromHealth()
}

// ResetAll resets all circuit breakers in the registry.
func (r *BreakerRegistry) ResetAll() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	count := 0
	for _, cb := range r.breakers {
		cb.Reset()
		count++
	}
	return count
}

// Status returns a snapshot of all breaker states for observability.
func (r *BreakerRegistry) Status() map[string]map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make(map[string]map[string]any, len(r.breakers))
	for name, cb := range r.breakers {
		cb.mu.Lock()
		state := cb.state
		credit := cb.creditTripped
		probing := cb.creditProbing
		forced := cb.forcedOpen
		pressure := cb.capacityPressure
		failCount := len(cb.failures)
		cb.mu.Unlock()
		var stateStr string
		switch state {
		case CircuitOpen:
			stateStr = "open"
		case CircuitHalfOpen:
			stateStr = "half_open"
		default:
			stateStr = "closed"
		}
		result[name] = map[string]any{
			"state":             stateStr,
			"credit_tripped":    credit,
			"credit_probing":    probing,
			"forced_open":       forced,
			"capacity_pressure": pressure,
			"recent_failures":   failCount,
			"allowed":           !credit && !forced && state != CircuitOpen,
		}
	}
	return result
}
