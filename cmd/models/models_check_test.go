package models

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestEvaluateModelChain_DetectsMissingRateKeyAndOpenBreaker(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "ks.enc"),
		Passphrase: "test-passphrase-kop322",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set(core.CanonicalProviderKeystoreName("unpriced-cloud"), "sk-unpriced"); err != nil {
		t.Fatalf("set key: %v", err)
	}
	if err := ks.Set(core.CanonicalProviderKeystoreName("open-breaker"), "sk-open"); err != nil {
		t.Fatalf("set key: %v", err)
	}

	pricing, err := core.LoadPricing(t.TempDir())
	if err != nil {
		t.Fatalf("load pricing: %v", err)
	}

	cfg := core.DefaultConfig()
	cfg.Models.Primary = "local-llm/qwen3-30b"
	cfg.Models.Fallback = []string{
		"unpriced-cloud/custom-v1",
		"nokey-cloud/model-a",
		"open-breaker/model-b",
	}
	cfg.Providers = map[string]core.ProviderConfig{
		"local-llm": {
			URL:     "http://127.0.0.1:8091",
			Format:  "openai",
			IsLocal: true,
		},
		"unpriced-cloud": {
			URL:    "https://api.unpriced.example",
			Format: "openai",
		},
		"nokey-cloud": {
			URL:             "https://api.nokey.example",
			Format:          "openai",
			UnmeteredReason: "flat subscription",
		},
		"open-breaker": {
			URL:             "https://api.open.example",
			Format:          "openai",
			UnmeteredReason: "flat subscription",
		},
	}

	report := evaluateModelChain(context.Background(), &cfg, modelCheckDeps{
		pricing:  pricing,
		keystore: ks,
		breakers: map[string]string{
			"local-llm":    "closed",
			"open-breaker": "open",
		},
	})

	if report.Ready {
		t.Fatalf("expected overall report.Ready == false, got true")
	}
	if len(report.Entries) != 4 {
		t.Fatalf("entries = %d, want 4", len(report.Entries))
	}

	// 0: local-llm -> ready
	if !report.Entries[0].Ready || !report.Entries[0].KeyPresent || !report.Entries[0].RateConfigured {
		t.Errorf("local-llm should be ready: %+v", report.Entries[0])
	}
	// 1: unpriced-cloud -> key present, rate missing -> not ready
	if report.Entries[1].Ready || !report.Entries[1].KeyPresent || report.Entries[1].RateConfigured {
		t.Errorf("unpriced-cloud should fail rate check only: %+v", report.Entries[1])
	}
	// 2: nokey-cloud -> rate configured (unmetered_reason), key missing -> not ready
	if report.Entries[2].Ready || report.Entries[2].KeyPresent || !report.Entries[2].RateConfigured {
		t.Errorf("nokey-cloud should fail key check only: %+v", report.Entries[2])
	}
	// 3: open-breaker -> breaker open -> not ready
	if report.Entries[3].Ready || report.Entries[3].BreakerState != "open" {
		t.Errorf("open-breaker should fail breaker check: %+v", report.Entries[3])
	}

	var buf bytes.Buffer
	renderModelChainCheckReport(&buf, report)
	out := buf.String()
	if !strings.Contains(out, "unpriced-cloud/custom-v1") || !strings.Contains(out, "no per-token rate") {
		t.Errorf("rendered report missing unpriced-cloud issue:\n%s", out)
	}
}

func TestEvaluateModelChain_LiveProbeSucceeds(t *testing.T) {
	pricing, err := core.LoadPricing(t.TempDir())
	if err != nil {
		t.Fatalf("load pricing: %v", err)
	}
	cfg := core.DefaultConfig()
	cfg.Models.Primary = "local-llm/qwen3-30b"
	cfg.Models.Fallback = nil
	cfg.Providers = map[string]core.ProviderConfig{
		"local-llm": {
			URL:     "http://127.0.0.1:8091",
			Format:  "openai",
			IsLocal: true,
		},
	}

	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"ok","model":"qwen3-30b","choices":[{"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)),
			}, nil
		}),
	}

	report := evaluateModelChain(context.Background(), &cfg, modelCheckDeps{
		pricing:    pricing,
		live:       true,
		httpClient: mockHTTP,
	})
	if !report.Ready || len(report.Entries) != 1 || report.Entries[0].LiveStatus != "ok" {
		t.Fatalf("expected live probe ok & ready, got %+v", report)
	}
}
