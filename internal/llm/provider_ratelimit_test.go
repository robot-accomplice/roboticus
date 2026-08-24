package llm

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// Provider rate-limit capture (KOP-191 (#439)).
//
// The point of this capture is attribution: a cloud failure must be separable into rate
// limiting, lack of funding, and a wrong request/response format. Before it, every
// provider failure collapsed into "provider degraded", which is unfalsifiable from a
// summary and which deferred the Kimi baselining for several releases on a cause the
// evidence later contradicted.

type stubDoer struct {
	responses []*http.Response
	i         int
}

func (s *stubDoer) Do(_ *http.Request) (*http.Response, error) {
	r := s.responses[s.i]
	s.i++
	return r, nil
}

func respWith(status int, headers map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: status, Header: h}
}

// drive sends n requests through the wrapped doer under a collector-scoped context,
// exactly as a turn would.
func drive(t *testing.T, responses ...*http.Response) *ProviderRateLimitObservation {
	t.Helper()
	collector := NewRateLimitCollector()
	ctx := WithRateLimitCollector(context.Background(), collector)
	doer := withRateLimitCapture(&stubDoer{responses: responses}, "deepseek")
	for range responses {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid/v1/chat", strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		if _, err := doer.Do(req); err != nil {
			t.Fatalf("do: %v", err)
		}
	}
	return collector.Observation()
}

// TestRateLimit_KeepsTheWORSTObservationNotTheLast is the assertion that makes this
// capture worth doing. Throttling shows in the APPROACH: headroom falls over a run.
// Recording the last call would report the recovered value and hide the descent, which
// is precisely the blindness that left the Gate 3 battery "external, cause undetermined".
func TestRateLimit_KeepsTheWORSTObservationNotTheLast(t *testing.T) {
	obs := drive(t,
		respWith(200, map[string]string{"x-ratelimit-remaining-requests": "500"}),
		respWith(200, map[string]string{"x-ratelimit-remaining-requests": "3"}),
		respWith(200, map[string]string{"x-ratelimit-remaining-requests": "480"}),
	)
	if obs == nil {
		t.Fatal("no observation recorded despite headers on every response")
	}
	if obs.RemainingRequests != 3 {
		t.Errorf("remaining_requests = %d, want 3 (the tightest headroom seen); recording the "+
			"last call reports %d and hides the approach to the ceiling", obs.RemainingRequests, 480)
	}
}

// TestRateLimit_UnknownIsNotHealthy pins the distinction the whole record exists to make.
// A provider that publishes nothing must yield NO observation, not a zero that reads as
// "you are out" and not a default that reads as "you are fine".
func TestRateLimit_UnknownIsNotHealthy(t *testing.T) {
	obs := drive(t, respWith(200, nil))
	if obs != nil {
		t.Fatalf("a provider publishing no rate-limit headers produced an observation %+v; "+
			"unknown must stay unknown, or the record asserts a fact nobody measured", obs)
	}
}

// TestRateLimit_ThrottleIsOnlyClaimedWhenTHEPROVIDERSaysSo. Latency is not evidence of
// throttling: slow-and-throttled and slow-and-busy are different claims, and inferring
// the first from the second would rebuild the unfalsifiable story this replaces.
func TestRateLimit_ThrottleIsOnlyClaimedWhenTHEPROVIDERSaysSo(t *testing.T) {
	if obs := drive(t, respWith(429, nil)); obs == nil || !obs.ThrottleShaped {
		t.Error("HTTP 429 must be recorded as throttle-shaped")
	}
	if obs := drive(t, respWith(200, map[string]string{"retry-after": "30"})); obs == nil || !obs.ThrottleShaped {
		t.Error("a Retry-After must be recorded as throttle-shaped even on a 200")
	}
	obs := drive(t, respWith(200, map[string]string{"x-ratelimit-remaining-requests": "5"}))
	if obs == nil {
		t.Fatal("expected an observation")
	}
	if obs.ThrottleShaped {
		t.Error("low headroom is not the provider SAYING it is throttling; claiming it would " +
			"reintroduce inference dressed as evidence")
	}
}

// TestRateLimit_KeepsTheLongestBackoffDemanded: the strongest statement the provider made
// about how hard it is throttling is the one worth keeping.
func TestRateLimit_KeepsTheLongestBackoffDemanded(t *testing.T) {
	obs := drive(t,
		respWith(200, map[string]string{"retry-after": "5"}),
		respWith(200, map[string]string{"retry-after": "60"}),
		respWith(200, map[string]string{"retry-after": "10"}),
	)
	if obs == nil || obs.RetryAfterSeconds != 60 {
		t.Errorf("retry_after = %v, want 60 (the longest backoff demanded this turn)", obs)
	}
}

// TestRateLimit_RecordsStatusesSoFundingIsVisibleBesideHeadroom. A 402 next to healthy
// headroom is what distinguishes cause 2 from cause 1.
func TestRateLimit_RecordsStatusesSoFundingIsVisibleBesideHeadroom(t *testing.T) {
	obs := drive(t, respWith(402, map[string]string{"x-ratelimit-remaining-requests": "900"}))
	if obs == nil {
		t.Fatal("expected an observation")
	}
	if len(obs.Statuses) != 1 || obs.Statuses[0] != 402 {
		t.Errorf("statuses = %v, want [402]: a payment failure must be visible next to headroom, "+
			"or funding and throttling stay indistinguishable", obs.Statuses)
	}
	if obs.ThrottleShaped {
		t.Error("402 is a funding signal, not a throttling signal; conflating them defeats the purpose")
	}
}

// TestRateLimit_CaptureCannotBeBypassed. There are two Do sites today (streaming and
// non-streaming) and a third added later must not escape capture. Wrapping the doer at
// construction is what guarantees that, so this asserts the constructors actually wrap
// rather than trusting each call site to remember.
func TestRateLimit_CaptureCannotBeBypassed(t *testing.T) {
	c, err := NewClientWithHTTP(&Provider{Name: "deepseek", URL: "https://example.invalid", Format: FormatOpenAI},
		&stubDoer{responses: []*http.Response{respWith(200, nil)}})
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}
	if _, wrapped := c.httpClient.(rateLimitRecordingDoer); !wrapped {
		t.Errorf("the injected doer is %T, not wrapped for capture: a Do site added later would "+
			"silently bypass rate-limit observation", c.httpClient)
	}
}

func boolPtr(b bool) *bool { return &b }

// TestAttribute_NamesTheCauseTheEvidenceSupports. Each branch must be reachable only
// from a signal the provider actually sent.
func TestAttribute_NamesTheCauseTheEvidenceSupports(t *testing.T) {
	cases := []struct {
		name    string
		obs     *ProviderRateLimitObservation
		balance *bool
		want    string
	}{
		{"429 is throttling", &ProviderRateLimitObservation{Statuses: []int{429}}, nil, CauseRateLimited},
		{"Retry-After is throttling", &ProviderRateLimitObservation{ThrottleShaped: true}, nil, CauseRateLimited},
		{"402 is funding", &ProviderRateLimitObservation{Statuses: []int{402}}, nil, CauseFundingExhausted},
		{"an exhausted balance is funding", &ProviderRateLimitObservation{Statuses: []int{500}}, boolPtr(true), CauseFundingExhausted},
		{"401 is authentication", &ProviderRateLimitObservation{Statuses: []int{401}}, nil, CauseAuthentication},
		{"403 is authentication", &ProviderRateLimitObservation{Statuses: []int{403}}, nil, CauseAuthentication},
		{"400 is our request format", &ProviderRateLimitObservation{Statuses: []int{400}}, nil, CauseRequestFormat},
		{"422 is our request format", &ProviderRateLimitObservation{Statuses: []int{422}}, nil, CauseRequestFormat},
	}
	for _, tc := range cases {
		if got, _ := AttributeProviderFailure(tc.obs, tc.balance); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestAttribute_SaysUndeterminedOutLoud is the assertion that keeps this honest. The
// v1.7.0 battery degraded with a read-body timeout and NO provider signal; the record
// must say so rather than let a reader supply a plausible story. Silence is what made
// "provider degraded" unfalsifiable in the first place.
func TestAttribute_SaysUndeterminedOutLoud(t *testing.T) {
	if got, all := AttributeProviderFailure(nil, nil); got != CauseUndetermined || len(all) != 0 {
		t.Errorf("no evidence at all: got %q/%v, want %q with no causes", got, all, CauseUndetermined)
	}
	// A timeout with no status and no headers is exactly the Gate 3 shape.
	timeoutShaped := &ProviderRateLimitObservation{Observed: true, RemainingRequests: RateLimitUnknown}
	if got, _ := AttributeProviderFailure(timeoutShaped, nil); got != CauseUndetermined {
		t.Errorf("a read-body timeout with no provider signal attributed to %q; it must stay %q, "+
			"because guessing here is the exact failure this record replaces", got, CauseUndetermined)
	}
}

// TestAttribute_PrecedenceIsByWhatTheOperatorMustDo. When several causes are evidenced,
// report the one that changes the next action: funding and auth are standing conditions
// that will not clear on their own, so they outrank throttling, which does.
func TestAttribute_PrecedenceIsByWhatTheOperatorMustDo(t *testing.T) {
	obs := &ProviderRateLimitObservation{Statuses: []int{429, 402}, ThrottleShaped: true}
	got, all := AttributeProviderFailure(obs, nil)
	if got != CauseFundingExhausted {
		t.Errorf("primary = %q, want %q: waiting out a rate limit never fixes an empty account", got, CauseFundingExhausted)
	}
	if len(all) < 2 {
		t.Errorf("causes = %v; both evidenced causes must be retained, or the record hides half of what happened", all)
	}
}

// TestAttribute_UnknownBalanceIsNotSolvency. nil balance means the probe could not
// answer; treating it as "funded" would clear the very cause we failed to rule out.
func TestAttribute_UnknownBalanceIsNotSolvency(t *testing.T) {
	obs := &ProviderRateLimitObservation{Statuses: []int{500}}
	got, _ := AttributeProviderFailure(obs, nil)
	if got == CauseFundingExhausted {
		t.Error("an unconsulted balance must not be reported as exhausted")
	}
	if got != CauseUndetermined {
		t.Errorf("a bare 500 with no other signal attributed to %q, want %q", got, CauseUndetermined)
	}
}

// TestRateLimit_NamesTheFAILINGProviderNotTheFallback. A turn that falls back from A to B
// ends with B returning 200. Naming B would mislabel A's failure AND send the balance
// probe to the wrong account, reporting "no balance_path" for a provider that was never
// the problem. Found by review, not by the original tests, which never spanned providers.
func TestRateLimit_NamesTheFAILINGProviderNotTheFallback(t *testing.T) {
	c := NewRateLimitCollector()
	c.Record("deepseek", respWith(402, nil)) // the provider that actually failed
	c.Record("moonshot", respWith(200, nil)) // successful fallback, speaks last
	c.Record("moonshot", respWith(200, map[string]string{"x-ratelimit-remaining-requests": "900"}))

	obs := c.Observation()
	if obs == nil {
		t.Fatal("expected an observation")
	}
	if obs.Provider != "deepseek" {
		t.Errorf("provider = %q, want \"deepseek\": the record must name the provider whose 402 it "+
			"carries, or the balance probe queries the wrong account", obs.Provider)
	}
	if len(obs.Statuses) != 1 || obs.Statuses[0] != 402 {
		t.Errorf("statuses = %v, want [402]", obs.Statuses)
	}
}

// TestRateLimit_ProviderStillNamedWhenNothingFailed keeps the other half: a header-only
// observation should still say who published it.
func TestRateLimit_ProviderStillNamedWhenNothingFailed(t *testing.T) {
	c := NewRateLimitCollector()
	c.Record("openai", respWith(200, map[string]string{"x-ratelimit-remaining-requests": "12"}))
	obs := c.Observation()
	if obs == nil || obs.Provider != "openai" {
		t.Errorf("header-only observation lost the provider name: %+v", obs)
	}
}

// TestChatHostBackendIsGPUAccelerated_CoversEveryPublishedGPUBackend. The daemon publishes
// "<id>-gpu" for every GPU binary it can build (cuda, rocm, sycl, vulkan). An enumeration
// of two backends told CUDA and ROCm users their GPU host was not accelerated — the same
// false hardware claim KOP-190 (#438) exists to remove, reintroduced one layer down.
func TestChatHostBackendIsGPUAccelerated_CoversEveryPublishedGPUBackend(t *testing.T) {
	for _, backend := range []string{"metal", "vulkan-gpu", "cuda-gpu", "rocm-gpu", "sycl-gpu"} {
		if !ChatHostBackendIsGPUAccelerated(backend) {
			t.Errorf("%q is a GPU-offloaded backend the daemon can publish, but is reported as not accelerated", backend)
		}
	}
	for _, backend := range []string{"cpu", ""} {
		if ChatHostBackendIsGPUAccelerated(backend) {
			t.Errorf("%q must not be reported as GPU-accelerated", backend)
		}
	}
}

// The balance memo must be keyed by PROVIDER. A single sync.Once memoized the first answer
// and applied it to whatever provider the observation later named, and Record renames the
// provider on every subsequent FAILING response. So a fallback deepseek -> moonshot carried
// deepseek's "out of credit" onto moonshot, and because CauseFundingExhausted outranks
// CauseAuthentication in the precedence list, a funded provider with an auth fault was
// recorded as out of funds -- and the operator would be sent to top up the wrong account.
func TestObservationWithAttribution_BalanceMemoIsKeyedByProvider(t *testing.T) {
	c := NewRateLimitCollector()

	var asked []string
	probe := func(_ context.Context, provider string) *bool {
		asked = append(asked, provider)
		exhausted := provider == "deepseek" // only deepseek is actually out of credit
		return &exhausted
	}

	// The turn starts on deepseek, which returns 402 (payment required).
	c.Record("deepseek", &http.Response{StatusCode: http.StatusPaymentRequired, Header: http.Header{}})
	first := c.ObservationWithAttribution(context.Background(), probe)
	if first == nil || first.Provider != "deepseek" {
		t.Fatalf("first observation should name deepseek; got %+v", first)
	}
	if first.BalanceExhausted == nil || !*first.BalanceExhausted {
		t.Fatalf("deepseek is out of credit; got %v", first.BalanceExhausted)
	}

	// It falls back to moonshot, which fails on AUTH, not funding.
	c.Record("moonshot", &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}})
	second := c.ObservationWithAttribution(context.Background(), probe)
	if second == nil || second.Provider != "moonshot" {
		t.Fatalf("second observation should name moonshot; got %+v", second)
	}
	if second.BalanceExhausted == nil || *second.BalanceExhausted {
		t.Fatalf("moonshot is FUNDED: its balance must be probed rather than inherited from "+
			"deepseek; got %v (probes asked: %v)", second.BalanceExhausted, asked)
	}
	// NOT asserted here, and deliberately: second.PrimaryCause is still CauseFundingExhausted,
	// because Statuses is turn-wide while Provider is singular, so deepseek's 402 attaches to a
	// record naming moonshot. That is a separate data-shape defect, filed as KOP-197 (#445), and it is a
	// different bug from this one -- fixing the memo is what made it visible, by making
	// balance_exhausted correct while primary_cause stayed wrong. Asserting it here would fail
	// for a reason this test does not own; deleting the observation would lose it.
	if len(asked) != 2 || asked[0] != "deepseek" || asked[1] != "moonshot" {
		t.Errorf("each provider must be probed once; asked=%v", asked)
	}
}
