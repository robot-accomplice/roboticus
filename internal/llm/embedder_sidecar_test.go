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

// vec768 builds a 768-d vector with `val` at index `idx`, zero elsewhere.
func vec768(idx int, val float64) []float64 {
	v := make([]float64, nomicEmbedDim)
	v[idx] = val
	return v
}

// validationServer serves the three probe vectors (in order) at /v1/embeddings.
func validationServer(t *testing.T, vecs [][]float64) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := make([]map[string]any, len(vecs))
		for i, v := range vecs {
			data[i] = map[string]any{"embedding": v}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return serverPort(t, srv)
}

func TestValidateSidecarEmbeddings_AcceptsWellFormed(t *testing.T) {
	// anchor=e0, near≈e0 (high cosine), far=e1 (orthogonal) -> near > far.
	near := make([]float64, nomicEmbedDim)
	near[0], near[1] = 0.9, 0.1
	port := validationServer(t, [][]float64{vec768(0, 1.0), near, vec768(1, 1.0)})

	ec := NewEmbeddingClient(SidecarProvider(port))
	if err := ValidateSidecarEmbeddings(context.Background(), ec); err != nil {
		t.Fatalf("well-formed sidecar embeddings should validate: %v", err)
	}
}

func TestValidateSidecarEmbeddings_RejectsWrongDimension(t *testing.T) {
	// 128-d vectors mimic the n-gram floor / a wrong model.
	small := func(idx int) []float64 { v := make([]float64, 128); v[idx] = 1; return v }
	port := validationServer(t, [][]float64{small(0), small(0), small(1)})
	ec := NewEmbeddingClient(SidecarProvider(port))
	if err := ValidateSidecarEmbeddings(context.Background(), ec); err == nil {
		t.Fatal("wrong-dimension vectors must fail validation (n-gram fallback / wrong model)")
	}
}

func TestValidateSidecarEmbeddings_RejectsDegenerate(t *testing.T) {
	zero := make([]float64, nomicEmbedDim)
	port := validationServer(t, [][]float64{zero, zero, zero})
	ec := NewEmbeddingClient(SidecarProvider(port))
	if err := ValidateSidecarEmbeddings(context.Background(), ec); err == nil {
		t.Fatal("zero-norm vectors must fail validation")
	}
}

func TestValidateSidecarEmbeddings_RejectsBadSemanticOrder(t *testing.T) {
	// near is orthogonal to anchor, far is close to anchor -> ordering violated.
	farClose := make([]float64, nomicEmbedDim)
	farClose[0], farClose[1] = 0.9, 0.1
	port := validationServer(t, [][]float64{vec768(0, 1.0), vec768(1, 1.0), farClose})
	ec := NewEmbeddingClient(SidecarProvider(port))
	if err := ValidateSidecarEmbeddings(context.Background(), ec); err == nil {
		t.Fatal("non-semantically-ordered embeddings must fail validation")
	}
}

// TestEmbedOpenAI_NoNomicPrefixForCloudModels pins the AD-8 correctness fix: a
// non-nomic embedding model (OpenAI/Voyage/Mistral/…) must receive the RAW text,
// not the nomic "search_document:" prefix, which would corrupt its embeddings.
func TestEmbedOpenAI_NoNomicPrefixForCloudModels(t *testing.T) {
	var gotInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.Unmarshal(body, &req)
		if len(req.Input) > 0 {
			gotInput = req.Input[0]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"embedding": vec768(0, 1.0)}}})
	}))
	t.Cleanup(srv.Close)
	port := serverPort(t, srv)

	ec := NewEmbeddingClient(&Provider{
		Name:           "openai",
		URL:            SidecarBaseURL(port),
		Format:         FormatOpenAI,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "text-embedding-3-small",
	})
	if _, err := ec.Embed(context.Background(), []string{"hello world"}, TaskSearchDocument); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotInput, "search_document:") {
		t.Fatalf("cloud embedding model must not get the nomic task prefix; got %q", gotInput)
	}
	if gotInput != "hello world" {
		t.Fatalf("cloud model should receive raw text, got %q", gotInput)
	}
}
