package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Mode() must report the tier actually being SERVED, not the one configured.
// This is the field-confirmed status-honesty bug: a provider IS configured
// (UsesFallback()==false), but at request time the provider is down and Embed
// silently degrades to the n-gram floor — and status STILL claimed "semantic"
// while recall ran on ngram. The signal must track RUNTIME, not config: this
// test fails if Mode() reverts to reflecting only whether a provider exists.
func TestMode_TracksRuntimeFallbackNotConfig(t *testing.T) {
	// up==true serves a real (non-ngramDim) provider vector; up==false 500s so
	// the configured provider degrades to the n-gram floor at runtime.
	up := true
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// A 3-dim vector is NOT ngramDim (128), so it is recognized as a genuine
		// semantic provider result.
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2,0.3]}]}`))
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Name:           "test-provider",
		URL:            ts.URL,
		Format:         FormatOpenAI,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "real-embed-model",
	})

	// A provider IS configured throughout: the static config check never flips.
	if ec.UsesFallback() {
		t.Fatal("precondition: a provider is configured, UsesFallback must be false")
	}

	// Before any call, no runtime fallback has been observed → semantic.
	if got := ec.Mode(); got != EmbedModeProvider {
		t.Fatalf("initial Mode = %q, want %q", got, EmbedModeProvider)
	}

	// Provider healthy: a real semantic embed keeps the reported tier semantic.
	if _, err := ec.Embed(context.Background(), []string{"hello"}, TaskClustering); err != nil {
		t.Fatalf("Embed (up): %v", err)
	}
	if got := ec.Mode(); got != EmbedModeProvider {
		t.Fatalf("Mode after healthy embed = %q, want %q", got, EmbedModeProvider)
	}
	if ec.RuntimeFallbackActive() {
		t.Fatal("RuntimeFallbackActive must be false after a healthy embed")
	}

	// Provider goes down: Embed degrades to n-gram at runtime (nil error, ngram
	// vector). The provider is STILL configured, so the OLD buggy Mode() would
	// keep reporting "semantic". The fix must report the n-gram floor.
	up = false
	res, err := ec.Embed(context.Background(), []string{"hello"}, TaskClustering)
	if err != nil {
		t.Fatalf("Embed (down) should degrade not error: %v", err)
	}
	if len(res) != 1 || len(res[0]) != ngramDim {
		t.Fatalf("expected runtime n-gram degrade (dim=%d), got dim=%d", ngramDim, len(res[0]))
	}
	if !ec.RuntimeFallbackActive() {
		t.Fatal("RuntimeFallbackActive must be true after a runtime degrade")
	}
	if got := ec.Mode(); got != EmbedModeFallback {
		t.Fatalf("Mode after runtime degrade = %q, want %q (the exact bug: a configured-but-down provider must report the served n-gram tier, not config-implied semantic)", got, EmbedModeFallback)
	}
	if ec.RuntimeFallbackAt().IsZero() {
		t.Fatal("RuntimeFallbackAt must be set after a runtime fallback, for diagnosability")
	}

	// Provider recovers: the signal is self-healing — a later genuine semantic
	// embed clears the runtime fallback, so Mode() returns to semantic rather
	// than latching the degraded tier forever.
	up = true
	if _, err := ec.Embed(context.Background(), []string{"hello"}, TaskClustering); err != nil {
		t.Fatalf("Embed (recovered): %v", err)
	}
	if ec.RuntimeFallbackActive() {
		t.Fatal("RuntimeFallbackActive must clear after the provider recovers")
	}
	if got := ec.Mode(); got != EmbedModeProvider {
		t.Fatalf("Mode after recovery = %q, want %q", got, EmbedModeProvider)
	}
}

// A caller-context cancellation is not a provider-health verdict: Embed returns
// the context error (not a degraded vector), so it must NOT flip the runtime
// signal to fallback. Otherwise an abandoned request would misreport a healthy
// embedder as degraded.
func TestMode_ContextCancelDoesNotMarkRuntimeFallback(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2,0.3]}]}`))
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Name: "test-provider", URL: ts.URL, Format: FormatOpenAI,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "real-embed-model",
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // abandoned before the call
	if _, err := ec.Embed(ctx, []string{"hello"}, TaskClustering); err == nil {
		t.Fatal("expected context error from a canceled Embed")
	}
	if ec.RuntimeFallbackActive() {
		t.Fatal("a canceled caller context must not be recorded as a provider runtime fallback")
	}
}
