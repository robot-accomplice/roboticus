package llm

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// Provider rate-limit capture (#439).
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
