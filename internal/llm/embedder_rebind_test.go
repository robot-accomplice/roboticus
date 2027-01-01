package llm

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"roboticus/internal/core"
)

// testEmbeddingClient builds a client with a caller-supplied http.Client and
// provider for white-box tests that talk to an httptest server. The provider is
// held in an atomic.Pointer, so it cannot be set via a struct literal.
func testEmbeddingClient(hc *http.Client, p *Provider) *EmbeddingClient {
	ec := &EmbeddingClient{httpClient: hc}
	ec.provider.Store(p)
	return ec
}

// cloudEmbedderCfg returns a config with a single non-local embedding provider so
// Rebind resolves to the semantic tier without a reachability probe (cloud
// providers are trusted as configured, so no network call is made).
func cloudEmbedderCfg() *core.Config {
	return &core.Config{
		// A turnkey provider is used only when named explicitly; auto-select is retired
		// (bundled-llama.cpp is the default). See rule bundled-llama-cpp-is-the-only-bundled-runtime-name.
		Memory: core.MemoryConfig{EmbeddingProvider: "cloud"},
		Providers: map[string]core.ProviderConfig{
			"cloud": {
				URL:            "https://embeddings.example",
				Format:         "openai",
				EmbeddingPath:  "/v1/embeddings",
				EmbeddingModel: "text-embedding-3-small",
				IsLocal:        false,
			},
		},
	}
}

// TestRebindPropagatesToExistingHolders is the regression guard for the
// boot-captured-embedder bug class. Consumers (memory, pipeline guards, plugin
// routes) capture the shared *EmbeddingClient once at boot. Provisioning must
// activate the semantic tier for those already-captured references without
// re-pointing each holder. Rebind swaps the provider in place, so a reference
// taken before the swap must observe the new tier after it — otherwise a
// dashboard "provision & activate" would silently leave guards on the n-gram
// floor while /status reports semantic.
func TestRebindPropagatesToExistingHolders(t *testing.T) {
	ec := NewEmbeddingClient(nil)
	holder := ec // a consumer that captured the client at construction time

	if !holder.UsesFallback() {
		t.Fatalf("new client with nil provider must start on the n-gram fallback")
	}

	tier := ec.Rebind(context.Background(), cloudEmbedderCfg(), 0)
	if tier.Mode != EmbedModeProvider {
		t.Fatalf("Rebind tier = %q, want %q", tier.Mode, EmbedModeProvider)
	}
	if holder.UsesFallback() {
		t.Fatalf("holder captured before Rebind still reports fallback; in-place swap did not propagate")
	}
	if got := holder.Mode(); got != EmbedModeProvider {
		t.Fatalf("holder.Mode() = %q after Rebind, want %q", got, EmbedModeProvider)
	}
	if got := holder.ProviderModel(); got != "text-embedding-3-small" {
		t.Fatalf("holder.ProviderModel() = %q, want text-embedding-3-small", got)
	}
}

// TestRebindToUnconfiguredFallsBack verifies Rebind degrades a previously
// semantic client back to the honest n-gram floor when the new config has no
// embedding provider, so the surfaced tier never overstates reality.
// The empty config selects the bundled sidecar, so the port is pinned to a free
// one: without it the result depends on whether a real sidecar holds
// DefaultSidecarPort on the host running the test.
func TestRebindToUnconfiguredFallsBack(t *testing.T) {
	t.Setenv(EnvEmbedderPort, strconv.Itoa(freeLoopbackPort(t)))

	ec := NewEmbeddingClient(nil)
	if tier := ec.Rebind(context.Background(), cloudEmbedderCfg(), 0); tier.Mode != EmbedModeProvider {
		t.Fatalf("precondition: want semantic after first Rebind, got %q", tier.Mode)
	}

	tier := ec.Rebind(context.Background(), &core.Config{}, 0)
	if tier.Mode != EmbedModeFallback {
		t.Fatalf("Rebind to empty cfg tier = %q, want %q", tier.Mode, EmbedModeFallback)
	}
	if !ec.UsesFallback() {
		t.Fatalf("client should report fallback after rebinding to an unconfigured cfg")
	}
}
