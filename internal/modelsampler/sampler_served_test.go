package modelsampler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// servedCfg is a local openai-format provider on a llama-server, as on loyd: the configured
// primary's id is not the served file name, and the chat host pins the served file.
func servedCfg(url string) *core.Config {
	cfg := &core.Config{}
	cfg.Models.Primary = "local-chat/gemma-4-12b-it-q4"
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF = core.GGUFSpecConfig{
		Repo:     "google/gemma-4-12B-it-qat-q4_0-gguf",
		Revision: "0000000000000000000000000000000000000000",
		File:     "gemma-4-12b-it-qat-q4_0.gguf",
		SHA256:   strings.Repeat("a", 64),
	}
	cfg.Providers = map[string]core.ProviderConfig{
		"local-chat": {URL: url + "/v1", Format: "openai", IsLocal: true},
	}
	return cfg
}

func modelsServer(t *testing.T, servedID string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"` + servedID + `"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSample_LocalOpenAIRecordsServedModel: every exercise row stores this snapshot at its start
// and end. The 2026-11-24 loyd rows said "unsupported_local_provider" and so recorded nothing
// about what answered; the served file must now be on the row, and a matching file is "ready".
func TestSample_LocalOpenAIRecordsServedModel(t *testing.T) {
	srv := modelsServer(t, "/Users/loyd/.roboticus/embedder/gemma-4-12b-it-qat-q4_0.gguf")
	got := Sample(context.Background(), servedCfg(srv.URL), "local-chat/gemma-4-12b-it-q4")
	if got.ServedModel != "gemma-4-12b-it-qat-q4_0.gguf" {
		t.Fatalf("ServedModel = %q, want the served file basename", got.ServedModel)
	}
	if got.StateClass != "ready" || !got.ProviderReachable || !got.ModelLoaded {
		t.Fatalf("matching served file must be ready+reachable+loaded: %+v", got)
	}
}

// TestSample_LocalOpenAIServedMismatch: a row whose label is not the served file must say so in
// its own state, so a mislabelled row is visible in the data even if the preflight is bypassed.
func TestSample_LocalOpenAIServedMismatch(t *testing.T) {
	srv := modelsServer(t, "gemma-4-12b-it-qat-q4_0.gguf")
	got := Sample(context.Background(), servedCfg(srv.URL), "local-chat/k2-horizon-1b-q8")
	if got.StateClass != "served_model_mismatch" || got.ModelLoaded {
		t.Fatalf("mislabel must be served_model_mismatch and not loaded: %+v", got)
	}
	if got.ServedModel != "gemma-4-12b-it-qat-q4_0.gguf" {
		t.Fatalf("ServedModel = %q, want what actually answered", got.ServedModel)
	}
}

// TestSample_LocalOpenAISilentServer: a server that will not name its model cannot be
// attributed; the snapshot says that instead of claiming ready.
func TestSample_LocalOpenAISilentServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	got := Sample(context.Background(), servedCfg(srv.URL), "local-chat/gemma-4-12b-it-q4")
	if got.StateClass != "served_model_unknown" || got.ServedModel != "" {
		t.Fatalf("silent server must be served_model_unknown: %+v", got)
	}
}
