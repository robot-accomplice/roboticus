package llm

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestRecordFailedAttempt_LocalLoadTimeoutDoesNotTripBreaker pins the stuck-breaker
// root cause: a slow LOCAL model that exceeds the inference deadline is loading or
// busy, not a down provider. Counting that timeout as a failure trips the breaker
// on the sole local route (no fallback) into a total outage that never self-
// recovers (RCA: bundled-chat breaker stuck open during the 14B's ~75s cold load
// while /health was 200 throughout). The exemption is narrow: it covers only
// deadline/timeout-class errors on a LOCAL provider; cloud timeouts and local hard
// failures still trip so routing fails over / stops hammering a dead route.
func TestRecordFailedAttempt_LocalLoadTimeoutDoesNotTripBreaker(t *testing.T) {
	pm := providerModel{provider: SidecarChatProviderName, model: BundledChatGGUF.File}
	timeoutErr := errors.New("context deadline exceeded awaiting headers")
	threshold := DefaultCircuitBreakerConfig().Threshold

	call := func(cb *CircuitBreaker, err error, isLocal bool, n int) {
		for i := 0; i < n; i++ {
			recordFailedAttempt(context.Background(), &Request{}, err, pm, cb, true, isLocal, false, nil, time.Now(), "", nil, nil)
		}
	}

	// LOCAL slow-load timeout: must NEVER trip, even well past threshold.
	local := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	call(local, timeoutErr, true, threshold+2)
	if !local.Allow() {
		t.Fatal("local load/deadline timeout must NOT trip the breaker (the sole local route would go dark and never self-recover)")
	}

	// CLOUD: the same timeout still trips — a remote provider timing out is a real
	// health signal, and there are fallbacks to rotate to.
	cloud := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	call(cloud, timeoutErr, false, threshold)
	if cloud.Allow() {
		t.Fatal("a cloud provider timeout must still trip the breaker so routing fails over")
	}

	// LOCAL hard failure (process gone): still trips. The supervisor restarts it;
	// the breaker should stop hammering a dead route. Only load/deadline timeouts
	// are exempt, not every local error.
	localDown := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	call(localDown, errors.New("dial tcp 127.0.0.1:11436: connection refused"), true, threshold)
	if localDown.Allow() {
		t.Fatal("a local hard failure (connection refused) must still trip; only load/deadline timeouts are exempt")
	}
}
