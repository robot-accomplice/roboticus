package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"roboticus/internal/httpx"
)

// Provider rate-limit capture (KOP-191 (#439)).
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
	// BalanceExhausted is the result of consulting the provider's balance endpoint on
	// failure. Nil means UNKNOWN (no balance_path declared, or the probe failed), which
	// is deliberately distinct from false.
	BalanceExhausted *bool `json:"balance_exhausted,omitempty"`
	// PrimaryCause and Causes are the attribution derived from the signals above. Written
	// so a reader does not have to re-derive it, and so "we could not tell" is recorded
	// explicitly as CauseUndetermined rather than left as an absence someone fills in
	// with a plausible story.
	PrimaryCause string   `json:"primary_cause,omitempty"`
	Causes       []string `json:"causes,omitempty"`
	// providerFromFailure records that Provider names a provider that actually FAILED, so a
	// later successful fallback cannot overwrite it. Unexported: an internal aggregation
	// rule, not part of the recorded fact.
	providerFromFailure bool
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
	// balances memoizes the balance probe PER PROVIDER. The turn's diagnostics are flushed
	// MANY times (every stage that records an event writes them), so an unmemoized probe
	// would fire a network call per flush instead of once per turn.
	//
	// Keyed by provider, because a single sync.Once was not: Record renames o.Provider on
	// every later FAILING response, so on a fallback A -> B the memo taken for A was applied
	// to the record once it named B. CauseFundingExhausted outranks CauseAuthentication, so a
	// funded provider with an auth fault was recorded as out of credit. That is the same
	// wrong-attribution defect the provider-naming fix removed, one layer down.
	balances map[string]*bool
}

func NewRateLimitCollector() *RateLimitCollector {
	return &RateLimitCollector{obs: newObservation(), balances: map[string]*bool{}}
}

// memoizedBalance probes a provider's balance at most once per turn PER PROVIDER, so a
// fallback never inherits the balance of the provider it fell back from. The probe runs
// outside the lock: it is a network call, and holding the collector mutex across it would
// block every concurrent Record for the probe's whole duration.
func (c *RateLimitCollector) memoizedBalance(ctx context.Context, provider string, probe func(context.Context, string) *bool) *bool {
	c.mu.Lock()
	if known, seen := c.balances[provider]; seen {
		c.mu.Unlock()
		return known
	}
	c.mu.Unlock()

	result := probe(ctx, provider)

	c.mu.Lock()
	defer c.mu.Unlock()
	// A concurrent flush may have probed the same provider first; keep the first answer so
	// the record cannot change under a reader that already saw it.
	if known, seen := c.balances[provider]; seen {
		return known
	}
	c.balances[provider] = result
	return result
}

// ObservationWithAttribution returns the turn's observation with the failure cause
// attributed, consulting the balance probe at most once per turn and only when a failure
// status was actually seen. Returns nil when nothing was observed.
//
// This is what the diagnostics flush calls. Attribution lives here rather than at a
// pipeline stage because the flush is the ONE path every turn takes, including turns that
// fail before any post-inference stage runs — which are precisely the turns this record
// exists to explain.
func (c *RateLimitCollector) ObservationWithAttribution(ctx context.Context, probeBalance func(context.Context, string) *bool) *ProviderRateLimitObservation {
	obs := c.Observation()
	if obs == nil {
		return nil
	}
	if len(obs.Statuses) > 0 && probeBalance != nil && obs.Provider != "" {
		obs.BalanceExhausted = c.memoizedBalance(ctx, obs.Provider, probeBalance)
	}
	obs.PrimaryCause, obs.Causes = AttributeProviderFailure(obs, obs.BalanceExhausted)
	return obs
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

// Record folds one provider response into the turn's worst-case view. Exported so callers
// outside this package (notably the pipeline's persistence tests) can drive the collector
// with a real http.Response instead of reaching through the doer.
func (c *RateLimitCollector) Record(provider string, resp *http.Response) {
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
	failed := resp.StatusCode < 200 || resp.StatusCode > 299
	learned := failed
	if failed {
		o.Statuses = append(o.Statuses, resp.StatusCode)
	}
	// Name the provider that FAILED, never whichever merely spoke last. A turn that falls
	// back from A to B ends with B returning 200, and attributing A's 402 to B would both
	// mislabel the record and send the balance probe to the wrong account. A provider name
	// from a non-failing response is kept only while no failure has been seen.
	if provider != "" && (failed || !o.providerFromFailure) {
		o.Provider = provider
		o.providerFromFailure = failed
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

// Attributed causes for a provider failure. These are the routine causes that must be
// told apart, plus an explicit UNDETERMINED so the record can say "we do not know"
// instead of implying a verdict it did not earn.
const (
	CauseRateLimited      = "rate_limited"
	CauseFundingExhausted = "funding_exhausted"
	CauseAuthentication   = "authentication"
	CauseRequestFormat    = "request_format"
	CauseUndetermined     = "undetermined"
)

// AttributeProviderFailure derives the cause(s) a provider failure is EVIDENCED by.
//
// Deterministic on purpose: this is classification from recorded signals, not a judgement
// call, so it is code rather than a model prompt. It only ever returns a cause the
// provider's own response supports. Latency is deliberately not an input — slow is not
// evidence of throttled, and treating it as such is how "provider degraded" became an
// unfalsifiable verdict in the first place.
//
// balanceExhausted is nil when no balance was consulted (provider declares no
// balance_path, or the probe failed), which is distinct from false.
func AttributeProviderFailure(obs *ProviderRateLimitObservation, balanceExhausted *bool) (primary string, all []string) {
	if obs == nil && balanceExhausted == nil {
		return CauseUndetermined, nil
	}
	seen := map[string]bool{}
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			all = append(all, c)
		}
	}
	if balanceExhausted != nil && *balanceExhausted {
		add(CauseFundingExhausted)
	}
	if obs != nil {
		if obs.ThrottleShaped {
			add(CauseRateLimited)
		}
		for _, status := range obs.Statuses {
			switch status {
			case http.StatusPaymentRequired:
				add(CauseFundingExhausted)
			case http.StatusTooManyRequests:
				add(CauseRateLimited)
			case http.StatusUnauthorized, http.StatusForbidden:
				add(CauseAuthentication)
			case http.StatusBadRequest, http.StatusUnprocessableEntity:
				add(CauseRequestFormat)
			}
		}
	}
	if len(all) == 0 {
		return CauseUndetermined, nil
	}
	// Precedence when several causes are evidenced in one turn: report the one that
	// changes the operator's next action most. Funding and auth are standing conditions
	// that will not clear on their own; rate limiting clears with time; a format fault is
	// ours to fix. Ordering by "what must a human do now" beats ordering by frequency.
	for _, c := range []string{CauseFundingExhausted, CauseAuthentication, CauseRequestFormat, CauseRateLimited} {
		if seen[c] {
			return c, all
		}
	}
	return CauseUndetermined, all
}

// balanceProbeTimeout bounds the extra call. It runs only on a turn that already failed,
// so it must never become a second source of latency on top of the first.
const balanceProbeTimeout = 5 * time.Second

// balanceExhausted consults this provider's balance endpoint and reports whether credit
// is gone. Returns nil for UNKNOWN: the provider declares no balance_path, there is no
// key, or the probe itself failed. Nil is not false, and callers must not read it as
// "funded" — that conflation is how a depleted account stays invisible.
func (c *Client) balanceExhausted(ctx context.Context) *bool {
	if c == nil || c.provider == nil || strings.TrimSpace(c.provider.BalancePath) == "" || c.apiKey == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, balanceProbeTimeout)
	defer cancel()
	endpoint := strings.TrimRight(c.provider.URL, "/") + "/" + strings.TrimLeft(strings.TrimSpace(c.provider.BalancePath), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil
	}
	// OpenAI-style balance shape (DeepSeek): {is_available, balance_infos:[...]}.
	var parsed struct {
		IsAvailable *bool `json:"is_available"`
	}
	if json.Unmarshal(body, &parsed) != nil || parsed.IsAvailable == nil {
		return nil
	}
	exhausted := !*parsed.IsAvailable
	return &exhausted
}

// ProviderBalanceExhausted reports whether the named provider is out of credit, or nil
// when that cannot be established. Called on provider FAILURE only.
func (s *Service) ProviderBalanceExhausted(ctx context.Context, provider string) *bool {
	if s == nil {
		return nil
	}
	client, ok := s.providers[strings.TrimSpace(provider)]
	if !ok {
		return nil
	}
	return client.balanceExhausted(ctx)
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
		rateLimitCollectorFrom(req.Context()).Record(d.provider, resp)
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
