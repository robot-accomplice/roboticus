package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// loydLikeCfg mirrors the loyd host that produced the mislabelled rows: a local openai-format
// provider on the chat host port, a configured primary whose id differs from the served file
// name, and the host pinned to the gemma QAT file.
func loydLikeCfg(providerURL string) *core.Config {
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
		"local-chat": {URL: providerURL, Format: "openai", IsLocal: true},
	}
	return cfg
}

const gemmaServedPath = "/Users/loyd/.roboticus/embedder/gemma-4-12b-it-qat-q4_0.gguf"

// TestServedModelMatchesLabel pins which label-to-file bindings count. Every row of a benchmark
// is attributed to its label, so a binding that accepts the wrong file makes every number in the
// run describe a different model than the one named. The 2026-11-24 loyd rows labelled
// k2-horizon-1b-q8 were answered by gemma-4-12b; that pair must be refused.
func TestServedModelMatchesLabel(t *testing.T) {
	cfg := loydLikeCfg("http://127.0.0.1:11436")
	cases := []struct {
		name   string
		label  string
		served string
		want   bool
	}{
		{"unconfigured label served by another file is refused", "local-chat/k2-horizon-1b-q8", gemmaServedPath, false},
		{"configured primary served by the configured host file", "local-chat/gemma-4-12b-it-q4", gemmaServedPath, true},
		{"configured primary served by a different file is refused", "local-chat/gemma-4-12b-it-q4", "/x/k2-horizon-1b-q8.gguf", false},
		{"label id is the served file name", "local-chat/k2-horizon-1b-q8.gguf", "/x/K2-Horizon-1B-Q8.gguf", true},
		{"label id is the served file stem", "local-chat/k2-horizon-1b-q8", "/x/k2-horizon-1b-q8.gguf", true},
		{"empty served is never a match", "local-chat/k2-horizon-1b-q8", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ServedModelMatchesLabel(cfg, tc.label, tc.served); got != tc.want {
				t.Fatalf("ServedModelMatchesLabel(%q, %q) = %v, want %v", tc.label, tc.served, got, tc.want)
			}
		})
	}
}

// TestServedModelMatchesLabel_CatalogBinding: a catalog ID is a reviewed label-to-file pin, so
// a label that names a catalog model matches exactly that model's pinned file.
func TestServedModelMatchesLabel_CatalogBinding(t *testing.T) {
	m := FloorChatModel()
	label := "local-chat/" + m.ID
	if !ServedModelMatchesLabel(&core.Config{}, label, "/any/dir/"+m.GGUF.File) {
		t.Fatalf("catalog id %q must match its pinned file %q", m.ID, m.GGUF.File)
	}
	if ServedModelMatchesLabel(&core.Config{}, label, "/any/dir/other.gguf") {
		t.Fatalf("catalog id %q must not match a different file", m.ID)
	}
}

func servedModelServer(t *testing.T, servedID string) *httptest.Server {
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

// TestVerifyLocalServedModels_RefusesMislabel is the RED case for the defect: exercising a label
// the server is not serving must fail before any row is written, and the error must name both
// the wanted label and the served file so the operator can see the mismatch.
func TestVerifyLocalServedModels_RefusesMislabel(t *testing.T) {
	srv := servedModelServer(t, gemmaServedPath)
	cfg := loydLikeCfg(srv.URL)

	_, err := VerifyLocalServedModels(context.Background(), cfg, []string{"local-chat/k2-horizon-1b-q8"})
	if err == nil {
		t.Fatal("exercising k2-horizon-1b-q8 while gemma is served must be refused")
	}
	for _, want := range []string{"k2-horizon-1b-q8", "gemma-4-12b-it-qat-q4_0.gguf"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal must name %q: %v", want, err)
		}
	}
}

// TestVerifyLocalServedModels_AcceptsAndReportsServed: the incumbent configured primary passes,
// and the binding carries the served file so the run can record what answered.
func TestVerifyLocalServedModels_AcceptsAndReportsServed(t *testing.T) {
	srv := servedModelServer(t, gemmaServedPath)
	cfg := loydLikeCfg(srv.URL + "/v1")

	got, err := VerifyLocalServedModels(context.Background(), cfg, []string{"local-chat/gemma-4-12b-it-q4"})
	if err != nil {
		t.Fatalf("configured primary served by the host file must pass: %v", err)
	}
	if len(got) != 1 || got[0].Label != "local-chat/gemma-4-12b-it-q4" || got[0].Served != "gemma-4-12b-it-qat-q4_0.gguf" {
		t.Fatalf("bindings = %+v, want one binding to gemma-4-12b-it-qat-q4_0.gguf", got)
	}
}

// TestVerifyLocalServedModels_SilentServerRefused: a server that will not say what it serves
// cannot be attributed, so it is refused rather than trusted.
func TestVerifyLocalServedModels_SilentServerRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	cfg := loydLikeCfg(srv.URL)
	if _, err := VerifyLocalServedModels(context.Background(), cfg, []string{"local-chat/gemma-4-12b-it-q4"}); err == nil {
		t.Fatal("a local server that does not report its model must be refused")
	}
}

// TestVerifyLocalServedModels_SkipsCloudAndOllama: cloud providers are not ours to attribute, and
// Ollama serves many models by name (its own sampler checks availability), so neither is probed.
func TestVerifyLocalServedModels_SkipsCloudAndOllama(t *testing.T) {
	cfg := &core.Config{Providers: map[string]core.ProviderConfig{
		"deepseek": {URL: "http://127.0.0.1:1", Format: "openai"},
		"ollama":   {URL: "http://127.0.0.1:1", Format: "ollama", IsLocal: true},
	}}
	got, err := VerifyLocalServedModels(context.Background(), cfg, []string{"deepseek/v4", "ollama/qwen3:8b"})
	if err != nil || len(got) != 0 {
		t.Fatalf("cloud and ollama must not be probed: bindings=%+v err=%v", got, err)
	}
}
