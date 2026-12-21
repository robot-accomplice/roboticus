package llm

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type deadlineCaptureDoer struct {
	t        *testing.T
	min      time.Duration
	max      time.Duration
	requests int
}

func (d *deadlineCaptureDoer) Do(req *http.Request) (*http.Response, error) {
	d.requests++
	deadline, ok := req.Context().Deadline()
	if !ok {
		d.t.Fatal("expected per-call request deadline")
	}
	remaining := time.Until(deadline)
	if remaining < d.min || remaining > d.max {
		d.t.Fatalf("deadline remaining = %v, want between %v and %v", remaining, d.min, d.max)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(
			`{"id":"ok","model":"m","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
		)),
		Header: make(http.Header),
	}, nil
}

func TestClientComplete_UsesRequestModelCallTimeoutPerCall(t *testing.T) {
	doer := &deadlineCaptureDoer{
		t:   t,
		min: 230 * time.Second,
		max: 240 * time.Second,
	}
	client, err := NewClientWithHTTP(&Provider{
		Name:        "moonshot",
		URL:         "https://api.moonshot.ai/v1",
		Format:      FormatOpenAI,
		TimeoutSecs: 120,
	}, doer)
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}

	resp, err := client.Complete(context.Background(), &Request{
		Model:            "kimi-k2.6",
		Messages:         []Message{{Role: "user", Content: "hello"}},
		ModelCallTimeout: 240 * time.Second,
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Content != "ok" {
		t.Fatalf("content = %q, want ok", resp.Content)
	}
	if doer.requests != 1 {
		t.Fatalf("requests = %d, want 1", doer.requests)
	}
}

func TestClientStream_UsesRequestModelCallTimeoutPerCall(t *testing.T) {
	doer := &deadlineCaptureDoer{
		t:   t,
		min: 230 * time.Second,
		max: 240 * time.Second,
	}
	client, err := NewClientWithHTTP(&Provider{
		Name:        "moonshot",
		URL:         "https://api.moonshot.ai/v1",
		Format:      FormatOpenAI,
		TimeoutSecs: 120,
	}, doer)
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}

	chunks, errs := client.Stream(context.Background(), &Request{
		Model:            "kimi-k2.6",
		Messages:         []Message{{Role: "user", Content: "hello"}},
		ModelCallTimeout: 240 * time.Second,
	})
	for chunk := range chunks {
		_ = chunk
	}
	for err := range errs {
		if err != nil {
			t.Fatalf("Stream error: %v", err)
		}
	}
	if doer.requests != 1 {
		t.Fatalf("requests = %d, want 1", doer.requests)
	}
}

// defaultProviderTimeout resolves the per-call bound: an explicit provider TimeoutSecs always wins,
// then locality picks the default. Pins the precedence config_models.go documents.
func TestDefaultProviderTimeout_Precedence(t *testing.T) {
	cases := []struct {
		name string
		p    *Provider
		want time.Duration
	}{
		{"nil provider falls back to remote", nil, defaultRemoteCallTimeout},
		{"explicit TimeoutSecs wins over locality", &Provider{IsLocal: true, TimeoutSecs: 45}, 45 * time.Second},
		{"local with no override gets the local default", &Provider{IsLocal: true}, defaultLocalCallTimeout},
		{"remote with no override gets the remote default", &Provider{IsLocal: false}, defaultRemoteCallTimeout},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := defaultProviderTimeout(c.p); got != c.want {
				t.Fatalf("defaultProviderTimeout = %s, want %s", got, c.want)
			}
		})
	}
}

// The local default must clear the measured completing band with real margin, or the margin failure
// this bound exists to fix reappears. RCA 2026-08-03 (long_mixed_topic_continuity): turns that
// COMPLETE take 174-240s, and the 300s cap killed the ones that crept past it as context grew. The
// bound must stay comfortably above that band (>= 2x the 240s max) and below the soak's 1200s
// per-turn budget, so a call still making progress is not killed but a genuinely stuck one is. A
// future change that tightens it back toward the measured band should fail here.
func TestDefaultLocalCallTimeout_ClearsMeasuredBandWithMargin(t *testing.T) {
	const observedCompletingMaxSeconds = 240
	const soakPerTurnBudget = 1200 * time.Second

	if defaultLocalCallTimeout < 2*observedCompletingMaxSeconds*time.Second {
		t.Fatalf("local call timeout %s leaves too thin a margin over the measured %ds completing band",
			defaultLocalCallTimeout, observedCompletingMaxSeconds)
	}
	if defaultLocalCallTimeout >= soakPerTurnBudget {
		t.Fatalf("local call timeout %s must stay below the soak's %s per-turn budget so the turn budget, "+
			"not the per-call bound, governs a genuinely runaway turn", defaultLocalCallTimeout, soakPerTurnBudget)
	}
	// A local model is legitimately slower than a remote API, so its bound must exceed the remote one.
	if defaultLocalCallTimeout <= defaultRemoteCallTimeout {
		t.Fatalf("local timeout %s must exceed the remote default %s", defaultLocalCallTimeout, defaultRemoteCallTimeout)
	}
}
