package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestSidecarProvider_BindsAndEmbedsViaOpenAIPath(t *testing.T) {
	// Stand in for llama-server's OpenAI-compatible /v1/embeddings. Capture the
	// request so we can assert the nomic task prefix was applied.
	var gotInputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Input []string `json:"input"`
			Model string   `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		gotInputs = req.Input
		// OpenAI-style envelope with a 768-d vector.
		vec := make([]float64, 768)
		vec[0] = 0.5
		resp := map[string]any{"data": []map[string]any{{"embedding": vec}}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)

	port := serverPort(t, srv)
	ec := NewEmbeddingClient(nil) // starts on the n-gram floor
	if !ec.UsesFallback() {
		t.Fatal("precondition: should start on fallback")
	}

	ec.BindProvider(SidecarProvider(port), SidecarRuntimeToken(BundledNomicGGUF))

	if ec.UsesFallback() {
		t.Fatal("after BindProvider the client must use the semantic tier")
	}
	vecs, err := ec.Embed(context.Background(), []string{"hello world"}, TaskSearchDocument)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != 768 {
		t.Fatalf("expected one 768-d vector, got %d vectors", len(vecs))
	}
	if ec.IsFallbackEmbedding(vecs[0]) {
		t.Fatal("vector should be from the sidecar, not the n-gram floor")
	}
	// The nomic task prefix must reach the server (search_document task).
	if len(gotInputs) != 1 || !strings.Contains(gotInputs[0], "search_document:") {
		t.Fatalf("expected nomic task prefix in input, got %q", gotInputs)
	}
}

func TestSidecarRuntimeToken_DistinctFingerprintFromOllama(t *testing.T) {
	ec := NewEmbeddingClient(SidecarProvider(DefaultSidecarPort))
	ec.setRuntimeVersion(SidecarRuntimeToken(BundledNomicGGUF))
	got := ec.CurrentEmbeddingVersion()
	// Fingerprint must carry the sidecar/GGUF token, not an Ollama runtime
	// version — so switching engines is detected as a re-embed trigger.
	if !strings.Contains(got, "sidecar-gguf-") {
		t.Fatalf("fingerprint missing sidecar token: %q", got)
	}
	if !strings.Contains(got, "nomic-embed-text-v1.5") {
		t.Fatalf("fingerprint missing model: %q", got)
	}
}

func TestSidecarURLs(t *testing.T) {
	if got := SidecarBaseURL(11435); got != "http://127.0.0.1:11435" {
		t.Fatalf("base URL = %q", got)
	}
	if got := SidecarHealthURL(11435); got != "http://127.0.0.1:11435/health" {
		t.Fatalf("health URL = %q", got)
	}
}

func serverPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}
