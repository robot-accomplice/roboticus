package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// sidecarDim is the nomic-embed vector width the bundled sidecar returns.
const sidecarDim = 768

// KOP-404: at boot the descriptors were embedded before the bundled sidecar
// bound, so they held 128-dim n-gram vectors while queries used 768-dim
// sidecar vectors. Cosine similarity of mismatched widths is 0, so every tool
// ranked 0. Descriptors embedded through a starting client must carry the
// sidecar's vectors once it binds.
func TestEmbedDescriptors_StartingClientWaitsForSidecar(t *testing.T) {
	ec := llm.NewStartingEmbeddingClient()
	reg := NewRegistry()
	reg.Register(&SendEmailTool{})

	done := make(chan error, 1)
	go func() { done <- reg.EmbedDescriptors(context.Background(), ec) }()

	select {
	case err := <-done:
		t.Fatalf("EmbedDescriptors returned before the sidecar bound (err=%v)", err)
	case <-time.After(50 * time.Millisecond):
	}

	ec.BindProvider(llm.SidecarProvider(fakeSidecar(t)), "sidecar-test")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	assertDescriptorDim(t, reg, sidecarDim)
}

// A provider change after the first embed (sidecar restart, Rebind) must
// re-embed the cached descriptors, or they keep vectors from the old provider.
func TestEmbedDescriptors_ProviderChangeHookReembeds(t *testing.T) {
	ec := llm.NewEmbeddingClient(nil) // n-gram floor
	reg := NewRegistry()
	reg.Register(&SendEmailTool{})
	if err := reg.EmbedDescriptors(context.Background(), ec); err != nil {
		t.Fatal(err)
	}

	ec.OnProviderChange(func() { _ = reg.EmbedDescriptors(context.Background(), ec) })
	ec.BindProvider(llm.SidecarProvider(fakeSidecar(t)), "sidecar-test")

	assertDescriptorDim(t, reg, sidecarDim)
}

func assertDescriptorDim(t *testing.T, reg *Registry, want int) {
	t.Helper()
	for _, d := range reg.Descriptors() {
		if len(d.Embedding) != want {
			t.Fatalf("descriptor %s has a %d-dim vector, want %d", d.Name, len(d.Embedding), want)
		}
	}
}

// fakeSidecar serves one 768-dim vector per input at /v1/embeddings.
func fakeSidecar(t *testing.T) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]map[string]any, len(req.Input))
		for i := range data {
			v := make([]float64, sidecarDim)
			v[i%sidecarDim] = 1
			data[i] = map[string]any{"embedding": v}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}
