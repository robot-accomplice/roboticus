package statusview

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// KOP-418 site 4. vince and arnold declare the chat sidecar as [providers.local-qwen], not under
// the bundled name. /status must still show the model the sidecar SERVES, because a sidecar reuses
// an already-provisioned GGUF across restarts and can serve a model other than the configured one.
// The operator's provider name must stay in the label: it is the name their config and logs use.
func TestBuildSnapshot_OperatorNamedSidecarReportsServedModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"served.gguf"}]}`))
	}))
	defer srv.Close()
	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(llm.EnvChatSidecarPort, portStr)

	cfg := &core.Config{Providers: map[string]core.ProviderConfig{
		"local-qwen": {URL: llm.SidecarBaseURL(port), IsLocal: true},
	}}
	cfg.Models.Primary = "local-qwen/configured.gguf"
	cfg.Models.LocalChatHost.Enable = true

	snap, err := BuildSnapshot(context.Background(), nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := "local-qwen/served.gguf"; snap.Model != want {
		t.Fatalf("snap.Model = %q, want %q (served model under the operator's provider name)", snap.Model, want)
	}
}
