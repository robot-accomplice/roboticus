package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"roboticus/internal/api"
	"roboticus/internal/llm"
)

// validatingSidecar serves /health and an OpenAI-compatible /v1/embeddings that
// returns 768-d vectors passing ValidateSidecarEmbeddings: the near probe is made
// nearly identical to the anchor and the far probe orthogonal, so the semantic
// ordering check (cos(anchor,near) > cos(anchor,far)) holds deterministically.
func validatingSidecar(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		var body struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		out := struct {
			Data []struct {
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}{}
		for i := range body.Input {
			vec := make([]float32, 768)
			switch i {
			case 0, 1: // anchor + near: same direction
				vec[0] = 1.0
			default: // far: orthogonal direction
				vec[1] = 1.0
			}
			out.Data = append(out.Data, struct {
				Embedding []float32 `json:"embedding"`
			}{Embedding: vec})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
}

// daemonForRebind builds a minimal daemon wired to a provider client and an
// appState, with the bundled sidecar port pointed at srv via env so the rebind
// path probes/validates the test server.
func daemonForRebind(t *testing.T, srv *httptest.Server) *Daemon {
	t.Helper()
	u := srv.URL[len("http://"):]
	_, portStr, ok := splitHostPort(u)
	if !ok {
		t.Fatalf("cannot parse port from %q", srv.URL)
	}
	t.Setenv(llm.EnvEmbedderPort, portStr)

	provider := &llm.Provider{
		Name:           "configured",
		URL:            "http://127.0.0.1:1", // unreachable on purpose: simulates a degraded provider
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	}
	d := &Daemon{
		cfg:         cfgWithInstanceDir(t.TempDir(), "ollama"),
		embedClient: llm.NewEmbeddingClient(provider),
		appState:    &api.AppState{},
	}
	return d
}

func splitHostPort(hostport string) (host, port string, ok bool) {
	for i := len(hostport) - 1; i >= 0; i-- {
		if hostport[i] == ':' {
			return hostport[:i], hostport[i+1:], true
		}
	}
	return "", "", false
}

// A runtime degrade with a healthy, validating bundled sidecar must rebind the
// shared client onto the sidecar — the core answer-fidelity guarantee: a
// configured provider serving floor-dim vectors gets replaced by the healthy
// semantic embedder instead of poisoning recall.
func TestRebindToBundledSidecar_HealthyRebinds(t *testing.T) {
	srv := validatingSidecar(t)
	t.Cleanup(srv.Close)
	d := daemonForRebind(t, srv)

	if !d.rebindToBundledSidecar(context.Background()) {
		t.Fatal("expected rebind onto the healthy bundled sidecar")
	}
	if got := d.appState.CurrentEmbeddingTier().Provider; got != llm.BundledEmbedderProviderName {
		t.Fatalf("appState tier not updated to bundled: provider=%q", got)
	}
	if d.embedClient.ProviderModel() == "" || d.embedClient.IsLocal() != true {
		t.Fatal("client was not rebound to the local bundled provider")
	}
}

// Honest-degrade: when the bundled sidecar is unhealthy the watcher must NOT
// rebind. Binding a broken endpoint would also poison recall — staying on the
// (degraded) configured provider is the honest, non-regressive choice.
func TestRebindToBundledSidecar_UnhealthyDoesNotRebind(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(down.Close)
	d := daemonForRebind(t, down)

	if d.rebindToBundledSidecar(context.Background()) {
		t.Fatal("must not rebind when the bundled sidecar is unhealthy")
	}
	if got := d.appState.CurrentEmbeddingTier().Provider; got == llm.BundledEmbedderProviderName {
		t.Fatal("tier must not be set to bundled when no rebind occurred")
	}
}

// The watcher must rebind exactly once per degrade episode (debounce) and re-arm
// only after the tier recovers — never thrash while the degrade persists. The
// flag is driven through the real Embed path (no test-only mutator on production
// code): a degrading provider trips it, a healthy one clears it.
func TestRuntimeRebindWatcher_DebouncesAndReArms(t *testing.T) {
	srv := validatingSidecar(t)
	t.Cleanup(srv.Close)
	d := daemonForRebind(t, srv) // configured provider points at 127.0.0.1:1 (refused)

	degrade := func() {
		// Connection refused -> embedOpenAI returns the n-gram floor (nil error) ->
		// recordRuntimeTier sets RuntimeFallbackActive.
		_, _ = d.embedClient.Embed(context.Background(), []string{"trip the degrade signal"}, llm.TaskSearchDocument)
	}

	// step replays the watcher loop body's decision (kept in sync with
	// runEmbedderRuntimeRebindWatcher) so the debounce contract is asserted
	// deterministically without depending on ticker timing.
	armed := true
	rebinds := 0
	step := func() {
		if !d.embedClient.RuntimeFallbackActive() {
			armed = true
			return
		}
		if !armed {
			return
		}
		if d.rebindToBundledSidecar(context.Background()) {
			rebinds++
			armed = false
		}
	}

	degrade()
	if !d.embedClient.RuntimeFallbackActive() {
		t.Fatal("degrading provider must trip the runtime-fallback flag")
	}
	step() // degrade present, armed -> rebind
	step() // degrade still present, latched -> no rebind
	if rebinds != 1 {
		t.Fatalf("expected exactly one rebind while degraded, got %d", rebinds)
	}

	// rebindToBundledSidecar bound the healthy bundled sidecar; a real Embed now
	// returns full-dim vectors and clears the flag, re-arming the latch.
	if _, err := d.embedClient.Embed(context.Background(), []string{"recovered"}, llm.TaskSearchDocument); err != nil {
		t.Fatalf("embed after rebind: %v", err)
	}
	if d.embedClient.RuntimeFallbackActive() {
		t.Fatal("flag must clear after rebinding to the healthy sidecar")
	}
	step() // recovered -> re-arm

	// Force a fresh degrade by re-pointing the client at the refused endpoint.
	d.embedClient.BindProvider(&llm.Provider{
		Name: "configured", URL: "http://127.0.0.1:1",
		Format: llm.FormatOpenAI, EmbeddingPath: "/v1/embeddings",
		EmbeddingModel: "nomic-embed-text", IsLocal: true,
	}, "")
	degrade()
	step() // fresh degrade -> rebind again
	if rebinds != 2 {
		t.Fatalf("expected a second rebind after recovery, got %d", rebinds)
	}
}

// The watcher goroutine must exit when its context is cancelled (no leak).
func TestRuntimeRebindWatcher_ExitsOnCancel(t *testing.T) {
	srv := validatingSidecar(t)
	t.Cleanup(srv.Close)
	d := daemonForRebind(t, srv)

	ctx, cancel := context.WithCancel(context.Background())
	d.startEmbedderRuntimeRebindWatcher(ctx)
	cancel()

	done := make(chan struct{})
	go func() { d.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runtime-rebind watcher did not exit on context cancel")
	}
}

// Engine gate: when the bundled engine is selected there is no separate
// configured provider to degrade, so the watcher must not even start.
func TestRuntimeRebindWatcher_NoopWhenBundledEngine(t *testing.T) {
	d := &Daemon{
		cfg:         cfgWithInstanceDir(t.TempDir(), "bundled"),
		embedClient: llm.NewEmbeddingClient(nil),
	}
	d.startEmbedderRuntimeRebindWatcher(context.Background())
	waitWithTimeout(t, &d.wg)
}
