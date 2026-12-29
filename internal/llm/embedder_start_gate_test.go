package llm

import (
	"context"
	"testing"
	"time"
)

// KOP-404: in bundled mode the boot path embedded before the sidecar bound, so
// every early vector came from the 128-dim n-gram floor while queries later used
// the 768-dim sidecar. Cosine similarity of mismatched lengths is 0, so tool
// ranking scored every tool 0. A starting client must make the early caller wait
// for the bind instead of silently serving n-gram vectors.

func TestStartingClient_EmbedWaitsForBindAndUsesSidecar(t *testing.T) {
	port := validationServer(t, [][]float64{vec768(0, 1)})
	ec := NewStartingEmbeddingClient()

	got := make(chan [][]float32, 1)
	go func() {
		v, err := ec.Embed(context.Background(), []string{"x"}, TaskSearchDocument)
		if err != nil {
			t.Error(err)
		}
		got <- v
	}()

	select {
	case <-got:
		t.Fatal("Embed returned before the sidecar bound; it must wait for the start gate")
	case <-time.After(50 * time.Millisecond):
	}

	ec.BindProvider(SidecarProvider(port), "sidecar-test")
	v := <-got
	if len(v) != 1 || len(v[0]) != nomicEmbedDim {
		t.Fatalf("want one %d-dim vector from the sidecar, got %d vectors (dim %d)", nomicEmbedDim, len(v), dimOf(v))
	}
}

// A sidecar that never binds must not block a turn forever: on expiry the client
// degrades to the n-gram floor, which is the honest tier when no embedder exists.
func TestStartingClient_TimeoutDegradesToNgram(t *testing.T) {
	ec := NewStartingEmbeddingClient()
	ec.startWait = 20 * time.Millisecond

	v, err := ec.Embed(context.Background(), []string{"x"}, TaskSearchDocument)
	if err != nil {
		t.Fatal(err)
	}
	if dimOf(v) != ngramDim {
		t.Fatalf("want n-gram dim %d after start timeout, got %d", ngramDim, dimOf(v))
	}
	if ec.Starting() {
		t.Fatal("gate must be open after the start wait expires")
	}
}

// A sidecar start failure is final for this boot: waiters must be released at
// once, not held for the full start wait.
func TestStartingClient_MarkStartFailedReleasesWaiters(t *testing.T) {
	ec := NewStartingEmbeddingClient()
	done := make(chan struct{})
	go func() {
		_, _ = ec.Embed(context.Background(), []string{"x"}, TaskSearchDocument)
		close(done)
	}()

	ec.MarkStartFailed("test: binary missing")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("MarkStartFailed did not release the waiting Embed")
	}
}

// Consumers that cached vectors (tool descriptors) must re-embed when the
// provider changes. The hook must see the new runtime version already set, so a
// re-embed fingerprints its vectors under the provider that produced them.
func TestProviderChangeHook_FiresAfterBindAndRebind(t *testing.T) {
	ec := NewStartingEmbeddingClient()
	var seen []string
	ec.OnProviderChange(func() { seen = append(seen, ec.runtimeVersion()) })

	ec.BindProvider(SidecarProvider(1), "sidecar-v1")
	ec.Rebind(context.Background(), cloudEmbedderCfg(), 0)

	if len(seen) != 2 {
		t.Fatalf("want the hook to fire on BindProvider and on Rebind, fired %d times", len(seen))
	}
	if seen[0] != "sidecar-v1" {
		t.Fatalf("hook ran before the runtime version was set: saw %q", seen[0])
	}
}

// A client built for a non-bundled engine has no start gate: Embed never waits.
func TestPlainClient_IsNotStarting(t *testing.T) {
	if NewEmbeddingClient(nil).Starting() {
		t.Fatal("a plain client must not report Starting")
	}
	var nilClient *EmbeddingClient
	if nilClient.Starting() {
		t.Fatal("a nil client must not report Starting")
	}
}

func dimOf(v [][]float32) int {
	if len(v) == 0 {
		return 0
	}
	return len(v[0])
}

// A sidecar that flaps rebinds the client to the same provider every few seconds. Each hook run
// re-embeds every tool descriptor, so a rebind that changes nothing must not run the hooks (#40).
// A change of provider still must.
func TestProviderChangeHook_SkipsARebindToTheSameProvider(t *testing.T) {
	ec := NewStartingEmbeddingClient()
	runs := 0
	ec.OnProviderChange(func() { runs++ })

	ec.BindProvider(SidecarProvider(1), "sidecar-v1")
	ec.BindProvider(SidecarProvider(1), "sidecar-v1")
	ec.BindProvider(SidecarProvider(1), "sidecar-v1")
	if runs != 1 {
		t.Fatalf("hooks ran %d times for three binds to one provider; want 1", runs)
	}
	ec.BindProvider(SidecarProvider(2), "sidecar-v1")
	if runs != 2 {
		t.Fatalf("hooks ran %d times; a bind to a new endpoint must run them", runs)
	}
	ec.BindProvider(SidecarProvider(2), "sidecar-v2")
	if runs != 3 {
		t.Fatalf("hooks ran %d times; a new runtime version is a new vector space and must run them", runs)
	}
}
