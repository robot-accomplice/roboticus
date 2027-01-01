package llm

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// strataModels is the exact /v1/models body Strata served on 2026-12-05 (port 8080, Q2_0 pack).
const strataModels = `{"object": "list", "data": [{"id": "qwen3.8-flash-next-q2_0", "object": "model", "created": 1796458413, "owned_by": "strata", "status": {"value": "loaded"}, "max_model_len": 32768, "context_length": 32768, "max_context_length": 32768, "limit": {"context": 32768, "output": 32760}, "meta": {"n_ctx": 32768, "llamaswap": {"max_output_tokens": 32760}}, "architecture": {"input_modalities": ["text", "image"], "output_modalities": ["text"]}}]}`

func modelsServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A local OpenAI-compatible server that is not the bundled chat host was budgeted from the model
// NAME. Recorded 2026-12-05, every turn on strata/qwen3.8-flash-next-q2_0:
// model_context_window=262144 model_context_window_source=table, while Strata served n_ctx 32768.
// The dispatch guard and the per-result admission bound then measured against a window 8x too big.
// The server reports its window; a local route must use it.
func TestLocalProviderWindowComesFromTheServer(t *testing.T) {
	srv := modelsServer(t, strataModels)
	svc := &Service{providers: map[string]*Client{
		"strata": {provider: &Provider{Name: "strata", URL: srv.URL, IsLocal: true}},
	}}
	window, source := svc.ContextWindowForRoute("strata/qwen3.8-flash-next-q2_0")
	if window != 32768 || source != WindowSourceProvider {
		t.Fatalf("window = (%d, %q), want (32768, %q): the server's own window", window, source, WindowSourceProvider)
	}
}

// Standalone llama-server exposes n_ctx_train (not serving n_ctx) in /v1/models and reports
// the live serving window in GET /props under default_generation_settings.n_ctx (#439).
// Configured aliases (e.g. llama-cpp/qwen3-30b-a3b) must still resolve to that serving n_ctx.
func TestLocalProviderWindowFallsBackToLlamaServerProps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"/models/Qwen3.6-35B-A3B-UD-Q2_K_XL.gguf","meta":{"n_ctx_train":262144}}]}`))
		case "/props":
			_, _ = w.Write([]byte(`{"default_generation_settings":{"n_ctx":32768},"model_path":"/models/Qwen3.6-35B-A3B-UD-Q2_K_XL.gguf"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	svc := &Service{providers: map[string]*Client{
		"llama-cpp": {provider: &Provider{Name: "llama-cpp", URL: srv.URL, IsLocal: true}},
	}}
	window, source := svc.ContextWindowForRoute("llama-cpp/qwen3-30b-a3b")
	if window != 32768 || source != WindowSourceProvider {
		t.Fatalf("window = (%d, %q), want (32768, %q): llama-server /props n_ctx", window, source, WindowSourceProvider)
	}
}

// Standalone llama-server also reports meta.n_ctx in /v1/models keyed by the full GGUF path.
// Configured model aliases must resolve to that single loaded GGUF's n_ctx (#439).
func TestLocalProviderWindowResolvesGGUFPathAliasFromModels(t *testing.T) {
	srv := modelsServer(t, `{"object":"list","data":[{"id":"/Users/operator/.roboticus/embedder/Qwen3.6-35B-A3B-UD-Q2_K_XL.gguf","meta":{"n_ctx":32768,"n_ctx_train":262144}}]}`)
	svc := &Service{providers: map[string]*Client{
		"llama-cpp": {provider: &Provider{Name: "llama-cpp", URL: srv.URL, IsLocal: true}},
	}}
	window, source := svc.ContextWindowForRoute("llama-cpp/qwen3-30b-a3b")
	if window != 32768 || source != WindowSourceProvider {
		t.Fatalf("window = (%d, %q), want (32768, %q): single-model GGUF path alias", window, source, WindowSourceProvider)
	}
}

// Controls: each case must fall back to the table, so the measured path is shown to be the
// only thing that changed the answer above.
func TestServedWindowFallsBackToTheTable(t *testing.T) {
	llamaCpp := modelsServer(t, `{"object":"list","data":[{"id":"qwen3.8-flash-next-q2_0","meta":{"n_ctx_train":262144}}]}`)
	otherModel := modelsServer(t, strataModels)
	remote := modelsServer(t, strataModels)
	svc := &Service{providers: map[string]*Client{
		// n_ctx_train is the TRAINING window, not what the server accepts: it must not count.
		"llamacpp": {provider: &Provider{Name: "llamacpp", URL: llamaCpp.URL, IsLocal: true}},
		"other":    {provider: &Provider{Name: "other", URL: otherModel.URL, IsLocal: true}},
		// A remote provider is never probed: its window is a published fact, and a probe would
		// add a network round trip to every turn.
		"remote": {provider: &Provider{Name: "remote", URL: remote.URL}},
		"down":   {provider: &Provider{Name: "down", URL: "http://127.0.0.1:1", IsLocal: true}},
	}}
	for _, route := range []string{
		"llamacpp/qwen3.8-flash-next-q2_0",
		"other/qwen3-32b", // the server lists a different model
		"remote/qwen3.8-flash-next-q2_0",
		"down/qwen3.8-flash-next-q2_0",
	} {
		window, source := svc.ContextWindowForRoute(route)
		if window != 262144 || source != WindowSourceTable {
			t.Errorf("%s: window = (%d, %q), want the table's (262144, %q)", route, window, source, WindowSourceTable)
		}
	}
}
