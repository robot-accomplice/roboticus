package llm

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"roboticus/internal/httpx"
)

// Provider rate-limit capture (#439).
//
// WHY THIS EXISTS. A cloud failure has three routine causes that must be told apart:
// rate limiting, lack of funding, and a wrong understanding of the request/response
// format. The framework could distinguish none of them. It SETS rate-limit headers on
// its own API and READS Retry-After for Telegram, but never read a rate-limit header
// from an LLM provider, so every provider failure collapsed into an unfalsifiable
// "provider degraded".
//
// That cost real work twice. The v1.7.0 Gate 3 battery failed with 25 stall warnings
// and 8 fallbacks reading "failed to read response body: context deadline exceeded",
// and could only be closed as "external, cause undetermined". Separately, the Kimi
// baselining was deferred since v1.3.0 as "404 Permission-denied despite funding" when
// the evidence points at a drifted endpoint instead.
//
// WHY EVERY RESPONSE, NOT JUST FAILURES. Throttling shows in the APPROACH, not at the
// moment of failure: providers degrade before they reject. Capturing only on failure
// can report ample headroom at the instant things broke while missing that headroom had
// been falling for ten minutes. The read is free (net/http has already parsed the
// headers; Get is a map lookup), and the record rides along on the per-turn diagnostics
// write that happens anyway, so it adds no write to a single-writer, always-contended
// state.db.

// Wire header names. These are protocol spellings, not magic values: the same fact is
// published under different names by different vendors, and a provider that uses none
// of them simply yields no observation.
var (
	remainingRequestHeaders = []string{
		"x-ratelimit-remaining-requests",
		"anthropic-ratelimit-requests-remaining",
		"x-ratelimit-remaining",
	}
	remainingTokenHeaders = []string{
		"x-ratelimit-remaining-tokens",
		"anthropic-ratelimit-tokens-remaining",
	}
	resetHeaders = []string{
		"x-ratelimit-reset-requests",
		"anthropic-ratelimit-requests-reset",
		"x-ratelimit-reset",
	}
)

// Unknown marks a field the provider did not publish. It is distinct from zero, which
// means "published, and you have none left" — the difference between "we cannot tell"
// and "you are out" is the whole point of this record.
const RateLimitUnknown = -1

// ProviderRateLimitObservation is the WORST observation seen across a turn, not the
// last. A turn can make several provider calls across retries and fallbacks, and
// aggregating to the last call would hide the run-up this exists to expose.
type ProviderRateLimitObservation struct {
	Provider          string `json:"provider,omitempty"`
	Observed          bool   `json:"observed"`
	RemainingRequests int    `json:"remaining_requests"`
	RemainingTokens   int    `json:"remaining_tokens"`
	RetryAfterSeconds int    `json:"retry_after_seconds"`
	Reset             string `json:"reset,omitempty"`
	// ThrottleShaped is true when the provider explicitly signalled throttling: HTTP
	// 429, or any Retry-After. It is deliberately NOT inferred from latency, because
	// slow-and-throttled and slow-and-busy are different claims and this record must
	// only assert what the provider said.
	ThrottleShaped bool `json:"throttle_shaped"`
	// Statuses seen this turn, so a 402/403 is visible next to the headroom figures.
	Statuses []int `json:"statuses,omitempty"`
}

func newObservation() *ProviderRateLimitObservation {
	return &ProviderRateLimitObservation{
		RemainingRequests: RateLimitUnknown,
		RemainingTokens:   RateLimitUnknown,
		RetryAfterSeconds: RateLimitUnknown,
	}
}

// RateLimitCollector accumulates the worst observation for one turn. Safe for
// concurrent calls because a turn may issue provider calls from more than one
// goroutine (verifier passes, parallel attempts).
type RateLimitCollector struct {
	mu  sync.Mutex
	obs *ProviderRateLimitObservation
}

func NewRateLimitCollector() *RateLimitCollector {
	return &RateLimitCollector{obs: newObservation()}
}

// Observation returns a copy of what was seen, or nil when no provider response in this
// turn published anything. Nil means UNKNOWN and callers must not read it as "healthy".
func (c *RateLimitCollector) Observation() *ProviderRateLimitObservation {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.obs.Observed {
		return nil
	}
	cp := *c.obs
	cp.Statuses = append([]int(nil), c.obs.Statuses...)
	return &cp
}

// record folds one provider response into the turn's worst-case view.
func (c *RateLimitCollector) record(provider string, resp *http.Response) {
	if c == nil || resp == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	o := c.obs
	// A response is worth recording when it teaches something attributable: a published
	// rate-limit signal, or a status that is not a plain success. A 200 carrying no
	// headers teaches nothing, and recording it would manufacture an "observation" that
	// asserts unknown values as if they had been measured.
	learned := resp.StatusCode < 200 || resp.StatusCode > 299
	if provider != "" {
		o.Provider = provider
	}
	if learned {
		o.Statuses = append(o.Statuses, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		o.ThrottleShaped = true
	}
	if v, ok := firstInt(resp.Header, remainingRequestHeaders); ok {
		o.RemainingRequests = minKnown(o.RemainingRequests, v)
		learned = true
	}
	if v, ok := firstInt(resp.Header, remainingTokenHeaders); ok {
		o.RemainingTokens = minKnown(o.RemainingTokens, v)
		learned = true
	}
	if raw := strings.TrimSpace(resp.Header.Get("retry-after")); raw != "" {
		o.ThrottleShaped = true
		learned = true
		if secs, err := strconv.Atoi(raw); err == nil {
			// Keep the LONGEST backoff demanded this turn: it is the strongest
			// statement the provider made about how hard it is throttling.
			if o.RetryAfterSeconds == RateLimitUnknown || secs > o.RetryAfterSeconds {
				o.RetryAfterSeconds = secs
			}
		}
	}
	for _, name := range resetHeaders {
		if v := strings.TrimSpace(resp.Header.Get(name)); v != "" {
			o.Reset = v
			learned = true
			break
		}
	}
	if learned {
		o.Observed = true
	}
}

// minKnown keeps the tightest headroom seen, treating unknown as "no value yet".
func minKnown(current, candidate int) int {
	if current == RateLimitUnknown || candidate < current {
		return candidate
	}
	return current
}

func firstInt(h http.Header, names []string) (int, bool) {
	for _, name := range names {
		raw := strings.TrimSpace(h.Get(name))
		if raw == "" {
			continue
		}
		if v, err := strconv.Atoi(raw); err == nil {
			return v, true
		}
	}
	return 0, false
}

type ctxKeyRateLimit struct{}

// WithRateLimitCollector scopes a collector to one turn. Context-scoped rather than a
// Client field because a Client is shared across turns and goroutines, so a field would
// race and would blend one turn's headroom into another's record.
func WithRateLimitCollector(ctx context.Context, c *RateLimitCollector) context.Context {
	return context.WithValue(ctx, ctxKeyRateLimit{}, c)
}

func rateLimitCollectorFrom(ctx context.Context) *RateLimitCollector {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(ctxKeyRateLimit{}).(*RateLimitCollector)
	return c
}

// rateLimitRecordingDoer captures every provider response.
//
// Wrapping the doer rather than patching call sites is deliberate: there are two Do
// sites today (streaming and non-streaming) and a third added later would silently
// bypass a per-call-site fix. A decorator cannot be bypassed, and needs no gate test to
// stay honest.
type rateLimitRecordingDoer struct {
	inner    httpx.HTTPDoer
	provider string
}

func (d rateLimitRecordingDoer) Do(req *http.Request) (*http.Response, error) {
	resp, err := d.inner.Do(req)
	if resp != nil && req != nil {
		rateLimitCollectorFrom(req.Context()).record(d.provider, resp)
	}
	return resp, err
}

// withRateLimitCapture wraps a doer so every provider response is observed. Returns the
// doer unchanged when there is nothing to wrap.
func withRateLimitCapture(inner httpx.HTTPDoer, provider string) httpx.HTTPDoer {
	if inner == nil {
		return nil
	}
	return rateLimitRecordingDoer{inner: inner, provider: provider}
}
