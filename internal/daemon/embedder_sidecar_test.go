package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// cfgWithInstanceDir returns a config whose InstanceDir resolves to dir (via an
// absolute Database.Path), so SidecarBinaryPath points inside the test temp.
func cfgWithInstanceDir(dir, engine string) *core.Config {
	c := &core.Config{}
	c.Database.Path = filepath.Join(dir, "state.db")
	c.Memory.EmbeddingEngine = engine
	return c
}

// The two no-op guarantees below are the degrade-not-regress contract: an
// existing install (engine unset) or one where the sidecar binary hasn't shipped
// yet must NOT spawn anything and must leave the embedder untouched.

func TestStartEmbedderSidecar_NoopWhenEngineNotBundled(t *testing.T) {
	// An explicit non-bundled engine must never start the sidecar (unset would
	// now resolve to bundled — the standing default — so use an explicit choice
	// to exercise the engine gate itself).
	d := &Daemon{cfg: cfgWithInstanceDir(t.TempDir(), "ollama")}
	d.startEmbedderSidecar(context.Background())
	if got := d.EmbedderSidecarState(); got != "" {
		t.Fatalf("no sidecar should run for a non-bundled engine; state=%q", got)
	}
	// No goroutine should have been registered.
	waitWithTimeout(t, &d.wg)
}

func TestStartEmbedderSidecar_NoopWhenBinaryMissing(t *testing.T) {
	d := &Daemon{cfg: cfgWithInstanceDir(t.TempDir(), "bundled")}
	d.startEmbedderSidecar(context.Background())
	if got := d.EmbedderSidecarState(); got != "" {
		t.Fatalf("no sidecar should run when binary is unprovisioned; state=%q", got)
	}
	waitWithTimeout(t, &d.wg)
}

func TestLlamaServerArgs(t *testing.T) {
	args := llamaServerArgs("/models/nomic.gguf", 11435)
	joined := strings.Join(args, " ")
	// Functional flags + the memory/CPU bounds that keep an embedding server from
	// over-allocating (the unbounded defaults consumed ~70% of host RAM).
	for _, want := range []string{
		"--model /models/nomic.gguf", "--embedding", "--pooling mean",
		// ubatch MUST equal ctx: an embedding is one sequence pooled in a single
		// physical batch, so a ubatch below ctx 500'd inputs in (512, 2048] and
		// silently degraded them to n-gram (F4 root).
		"--ctx-size 2048", "--batch-size 2048", "--ubatch-size 2048",
		"--parallel 1",
		// Threads are host-scaled (capped low; see resolveEmbedderThreads), not a
		// fixed constant.
		"--threads " + strconv.Itoa(resolveEmbedderThreads()),
		"--host 127.0.0.1", "--port 11435",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %v", want, args)
		}
	}
}

func TestProbeEmbedderHealth(t *testing.T) {
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(healthy.Close)
	if err := probeEmbedderHealth(context.Background(), portOf(t, healthy)); err != nil {
		t.Fatalf("expected healthy probe, got %v", err)
	}

	unhealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(unhealthy.Close)
	if err := probeEmbedderHealth(context.Background(), portOf(t, unhealthy)); err == nil {
		t.Fatal("expected unhealthy probe to error on non-200")
	}
}

// waitWithTimeout asserts the WaitGroup has no pending entries (so no sidecar
// goroutine was registered). A wrongly-spawned worker would block Wait forever.
func waitWithTimeout(t *testing.T, wg *sync.WaitGroup) {
	t.Helper()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a sidecar goroutine was registered when none should have been")
	}
}

func portOf(t *testing.T, srv *httptest.Server) int {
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

// KOP-404: the supervisor reports the sidecar unavailable when its context is
// cancelled. At daemon shutdown that is not an outage. A rebind there probes
// with a dead context, logs a false "unavailable" warning, swaps the shared
// client to the n-gram floor and re-embeds every tool descriptor during drain.
// The handler must leave the binding alone when the daemon itself is stopping.
func TestEmbedderSidecarUnavailable_DaemonShutdownKeepsBinding(t *testing.T) {
	ec := llm.NewEmbeddingClient(nil)
	ec.BindProvider(llm.SidecarProvider(llm.DefaultSidecarPort), "sidecar-test")
	before := ec.CurrentEmbeddingVersion()
	var changes int
	ec.OnProviderChange(func() { changes++ })
	d := &Daemon{cfg: cfgWithInstanceDir(t.TempDir(), "bundled"), embedClient: ec}

	daemonCtx, cancel := context.WithCancel(context.Background())
	cancel()
	d.onEmbedderSidecarUnavailable(daemonCtx)

	if changes != 0 {
		t.Fatalf("daemon shutdown must not rebind the shared embedder; provider changes=%d", changes)
	}
	if got := ec.CurrentEmbeddingVersion(); got != before {
		t.Fatalf("embedding version changed at shutdown: %q -> %q", before, got)
	}
}

// The other side of the same handler: when the daemon is still running (the
// sidecar crashed, or an upgrade quiesced it), the binding to the dead sidecar
// must go. Otherwise each Embed silently falls back to n-gram vectors that
// carry the sidecar's version label.
func TestEmbedderSidecarUnavailable_LiveDaemonRebinds(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	u, _ := url.Parse(dead.URL)
	dead.Close()
	t.Setenv(llm.EnvEmbedderPort, u.Port())

	ec := llm.NewEmbeddingClient(nil)
	ec.BindProvider(llm.SidecarProvider(llm.DefaultSidecarPort), "sidecar-test")
	var changes int
	ec.OnProviderChange(func() { changes++ })
	d := &Daemon{cfg: cfgWithInstanceDir(t.TempDir(), "bundled"), embedClient: ec}

	d.onEmbedderSidecarUnavailable(context.Background())

	if changes != 1 {
		t.Fatalf("a live daemon must rebind away from the dead sidecar; provider changes=%d", changes)
	}
	if ec.ProviderModel() != "" {
		t.Fatal("expected the n-gram floor after the sidecar went away")
	}
}
