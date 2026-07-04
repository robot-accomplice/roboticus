package llm

import (
	"time"

	"github.com/rs/zerolog/log"
)

// Runtime-tier signal: the counterpart to the static UsesFallback() config
// check. UsesFallback reports whether a provider is CONFIGURED; the signal here
// reports whether the configured provider is actually SERVING semantic vectors
// right now, or has silently degraded to the n-gram floor at request time
// (provider down / unreachable / unusable response). Mode() reads it so status
// surfaces report the tier being served, not merely the tier configured — the
// field-confirmed status-honesty bug where /api/agent/status said "semantic"
// while recall ran on the n-gram floor.

// RuntimeFallbackActive reports whether the most recent provider embed call
// degraded to the n-gram floor at runtime. Distinct from UsesFallback (which is
// the static "no provider configured" check): this reflects a configured
// provider that is failing at request time. A nil client has no runtime signal.
func (ec *EmbeddingClient) RuntimeFallbackActive() bool {
	return ec != nil && ec.runtimeFallback.Load()
}

// RuntimeFallbackAt returns the time of the last recorded runtime fallback, or
// the zero time when none has occurred. Surfaces the degradation for diagnosis.
func (ec *EmbeddingClient) RuntimeFallbackAt() time.Time {
	if ec == nil {
		return time.Time{}
	}
	ns := ec.runtimeFallbackAt.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// recordRuntimeTier updates the runtime-fallback signal from the outcome of a
// provider embed call. It is the single chokepoint: Embed funnels every
// provider result through it. When a provider is configured but the returned
// vectors carry the n-gram dimensionality, the call silently degraded at
// runtime — set the flag and log it (no-silent-failure). A genuine provider
// vector clears the flag so the signal is self-healing when the provider
// recovers.
func (ec *EmbeddingClient) recordRuntimeTier(vecs [][]float32) {
	degraded := len(vecs) > 0 && ec.IsFallbackEmbedding(vecs[0])
	if degraded {
		if ec.runtimeFallback.CompareAndSwap(false, true) {
			log.Warn().Msg("embedding: configured provider degraded to n-gram fallback at runtime; status now reports ngram-fallback until it recovers")
		}
		ec.runtimeFallbackAt.Store(time.Now().UnixNano())
		return
	}
	ec.runtimeFallback.Store(false)
}
