package modelsampler

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// bundledChatCfg is an enabled bundled chat host config pinned to a GGUF file.
func bundledChatCfg() *core.Config {
	cfg := &core.Config{}
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = "Qwen2.5-7B-Instruct-Q4_K_M.gguf"
	return cfg
}

const bundledChatModel = "bundled-llama.cpp/Qwen2.5-7B-Instruct-Q4_K_M.gguf"

// TestSampleBundledChatHost_ReachableIsReadyNotUnconfigured is the core fix: the
// bundled chat host is a synthetic, key-free provider that ProvidersFromConfig
// injects at route-build time — it is NOT in cfg.Providers. The raw-map lookup
// therefore mislabeled a perfectly-running bundled primary as
// "provider_unconfigured", which surfaced as a scary [state: provider_unconfigured]
// annotation on exercise rows and dashboard health. Recognize the bundled route
// and probe its sidecar instead.
func TestSampleBundledChatHost_ReachableIsReadyNotUnconfigured(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("split httptest addr: %v", err)
	}
	t.Setenv(llm.EnvChatSidecarPort, port)

	got := Sample(context.Background(), bundledChatCfg(), bundledChatModel)

	if got.StateClass == "provider_unconfigured" {
		t.Fatalf("bundled chat host mislabeled provider_unconfigured: %+v", got)
	}
	if got.StateClass != "ready" {
		t.Fatalf("reachable bundled sidecar StateClass = %q, want ready:\n%+v", got.StateClass, got)
	}
	if !got.ProviderReachable || !got.ModelAvailable || !got.ModelLoaded {
		t.Fatalf("healthy bundled sidecar must set ProviderReachable, ModelAvailable, and ModelLoaded: %+v", got)
	}
	if !got.IsLocal {
		t.Fatalf("bundled chat host must be marked local: %+v", got)
	}
}

// TestSampleBundledChatHost_UnreachableIsUnreachableNotUnconfigured proves an
// enabled-but-down sidecar reports the truthful transient state, never the
// misleading "unconfigured" (which implies operator misconfiguration).
func TestSampleBundledChatHost_UnreachableIsUnreachableNotUnconfigured(t *testing.T) {
	// A closed port on loopback: pick one the test server just released.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("split httptest addr: %v", err)
	}
	srv.Close() // now nothing is listening on that port
	t.Setenv(llm.EnvChatSidecarPort, port)

	got := Sample(context.Background(), bundledChatCfg(), bundledChatModel)

	if got.StateClass == "provider_unconfigured" {
		t.Fatalf("down bundled sidecar mislabeled provider_unconfigured: %+v", got)
	}
	if got.StateClass != "provider_unreachable" {
		t.Fatalf("down bundled sidecar StateClass = %q, want provider_unreachable:\n%+v", got.StateClass, got)
	}
}
