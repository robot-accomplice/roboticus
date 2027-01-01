package daemon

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

// pruneUnreachableBundledChat must drop ONLY the bundled-llama.cpp provider when the
// sidecar is unreachable, leaving configured/cloud providers intact so a
// daemon-down `models exercise` of other providers still works (and a bundled-host
// exercise fails honest with a warning, not a raw mid-warmup connection-refused).
func TestPruneUnreachableBundledChat(t *testing.T) {
	bundled := llm.Provider{Name: llm.SidecarChatProviderName}
	cloud := llm.Provider{Name: "openrouter"}

	// Unreachable: bundled dropped, cloud kept.
	got := pruneUnreachableBundledChat([]llm.Provider{cloud, bundled}, func() bool { return false })
	if len(got) != 1 || got[0].Name != "openrouter" {
		t.Fatalf("unreachable: got %#v, want only openrouter", names(got))
	}

	// Reachable: both kept.
	got = pruneUnreachableBundledChat([]llm.Provider{cloud, bundled}, func() bool { return true })
	if len(got) != 2 {
		t.Fatalf("reachable: got %v, want both providers", names(got))
	}

	// No bundled provider: probe must not even be consulted (would panic if called).
	got = pruneUnreachableBundledChat([]llm.Provider{cloud}, func() bool {
		t.Fatal("reachability probe must not run when no bundled provider is present")
		return false
	})
	if len(got) != 1 || got[0].Name != "openrouter" {
		t.Fatalf("no-bundled: got %v, want openrouter unchanged", names(got))
	}
}

func names(ps []llm.Provider) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

func benchCfg(t *testing.T, disabled ...string) *core.Config {
	t.Helper()
	cfg := &core.Config{}
	cfg.Providers = map[string]core.ProviderConfig{
		"deepseek": {URL: "https://api.deepseek.com", Format: "openai"},
		"venice":   {URL: "https://api.venice.ai", Format: "openai", X402Enabled: true},
	}
	cfg.DisabledBundledProviders = disabled
	return cfg
}

// The money one. `models exercise` dispatches REAL, BILLABLE API calls, so a provider the operator
// explicitly disabled must never appear in the benchmark provider set.
//
// benchmarkProviders used to hand-roll the mapping that llm.ProvidersFromConfig declares itself the
// single source of, and had drifted: it never read DisabledBundledProviders at all (KOP-101 (#335)). Nothing
// enforced the mirroring, which is why it drifted twice in one cycle.
func TestBenchmarkProviders_NeverIncludesADisabledProvider(t *testing.T) {
	got := benchmarkProviders(benchCfg(t, "venice"))

	for _, p := range got {
		if p.Name == "venice" {
			t.Fatal("a disabled provider reached the benchmark set: `models exercise` would send real, billable calls to a provider the operator turned off")
		}
	}
	if !hasProvider(got, "deepseek") {
		t.Error("disabling one provider must not drop the others")
	}
}

// The second drift: X402Enabled was dropped entirely, so micropayment config was silently absent
// from every benchmark run. Any field added upstream had to be mirrored here by hand, with nothing
// enforcing it. This asserts the DELEGATION carries fields through, rather than asserting that one
// particular field is copied -- a per-field assertion would be the same mistake in test form.
func TestBenchmarkProviders_CarriesProviderFieldsThroughFromTheSingleSource(t *testing.T) {
	cfg := benchCfg(t)
	got := benchmarkProviders(cfg)

	want, _ := llm.ProvidersFromConfig(cfg)
	if len(want) == 0 {
		t.Fatal("fixture produced no providers; the comparison would be vacuous")
	}
	for _, w := range want {
		g, ok := findProvider(got, w.Name)
		if !ok {
			t.Errorf("%s is in the single source but missing from the benchmark set", w.Name)
			continue
		}
		if g.X402Enabled != w.X402Enabled || g.URL != w.URL || g.Format != w.Format {
			t.Errorf("%s differs from the single source: benchmark=%+v single-source=%+v", w.Name, g, w)
		}
	}
}

// What is genuinely benchmark-specific, and must NOT be delegated away: this runtime registers the
// bundled-llama.cpp route even when the host is DISABLED, because benchmarking a host the operator has
// not turned on is a legitimate request. pruneUnreachableBundledChat keeps that honest by dropping
// it when nothing is serving the port.
//
// The daemon's boot path deliberately does the opposite (assembleChatProviders): registering an
// unreachable route there costs the request path, which is the KOP-99 (#333) outage. The two rules differ for
// a reason, and collapsing them into one would reintroduce it.
func TestBenchmarkProviders_RegistersTheBundledChatRouteEvenWhenDisabled(t *testing.T) {
	got := benchmarkProviders(benchCfg(t))

	if !hasProvider(got, llm.SidecarChatProviderName) {
		t.Error("`models exercise bundled-llama.cpp/<gguf>` must be able to benchmark a host the operator has not enabled")
	}
}

func hasProvider(providers []llm.Provider, name string) bool {
	_, ok := findProvider(providers, name)
	return ok
}

func findProvider(providers []llm.Provider, name string) (llm.Provider, bool) {
	for _, p := range providers {
		if p.Name == name {
			return p, true
		}
	}
	return llm.Provider{}, false
}

// A benchmark must not require the daemon in order to measure a local model.
//
// THE DEFECT THIS PINS. Local models moved behind a sidecar the daemon owns, and the benchmark
// runtime only ever PROBED for it. With the daemon stopped, the probe failed, the bundled provider
// was pruned, and `models exercise` could not measure a local model at all. The advice it logged,
// start the daemon, contradicts the documented practice the preflight itself prints: a daemon
// running during a benchmark adds host and writer contention that skews the measurement. The
// operator was told to choose between measuring a local model and measuring it cleanly.
//
// ensureBenchmarkChatSidecar closes that by starting the host itself. This test covers the two
// decisions it makes WITHOUT starting a process: it must not start one when the host is disabled
// by config, and it must not start a second one when something is already serving the port, which
// would race two processes onto the same loopback port.
func TestEnsureBenchmarkChatSidecar_DoesNotStartWhatItShouldNotOwn(t *testing.T) {
	t.Run("disabled by config", func(t *testing.T) {
		cfg := core.DefaultConfig()
		cfg.Models.LocalChatHost.Enable = false
		stop, started, err := ensureBenchmarkChatSidecar(context.Background(), &cfg)
		if started || err != nil {
			t.Fatalf("a disabled chat host must start nothing and report no error; started=%v err=%v", started, err)
		}
		stop() // always safe
	})

	t.Run("nil config", func(t *testing.T) {
		stop, started, err := ensureBenchmarkChatSidecar(context.Background(), nil)
		if started || err != nil {
			t.Fatalf("no config means no host to start and nothing to report; started=%v err=%v", started, err)
		}
		stop()
	})

	t.Run("already serving is adopted, not duplicated", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		port := srv.Listener.Addr().(*net.TCPAddr).Port
		t.Setenv(llm.EnvChatSidecarPort, strconv.Itoa(port))

		cfg := core.DefaultConfig()
		cfg.Models.LocalChatHost.Enable = true
		stop, started, err := ensureBenchmarkChatSidecar(context.Background(), &cfg)
		if started {
			t.Fatal("something is already serving the sidecar port; starting a second process " +
				"would race two llama-servers onto one loopback port")
		}
		// The stub answers /health but not /v1/models, so the run must REFUSE rather than adopt a
		// process whose model it cannot confirm: measuring the wrong model under the right label is
		// the failure this check exists to prevent.
		if err == nil {
			t.Fatal("a sidecar that will not say which model it serves must fail the run, not be " +
				"adopted: every row would carry a label the answers do not match")
		}
		stop()
	})
}

// The stop function must never be nil, on any path. A runtime that has to nil-check its own
// teardown grows a leak the first time a caller forgets.
func TestEnsureBenchmarkChatSidecar_StopIsAlwaysCallable(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.LocalChatHost.Enable = false
	stop, _, _ := ensureBenchmarkChatSidecar(context.Background(), &cfg)
	if stop == nil {
		t.Fatal("stop must be callable even when nothing was started")
	}
	stop()
	stop() // idempotent: Close may run after an error path already tore down
}

// llama-server started with `--model <path>` and no `--alias` reports the FULL PATH as its model
// id. The guard compares artifact basenames, so it must reduce the served id to its basename
// first. Without that, a sidecar serving exactly the pinned GGUF is refused as "the wrong model",
// and the run fails before it measures anything. That happened on a real host: the adopted
// sidecar served the right file under its absolute path. A different basename must still be
// refused, because adopting it would label every row with a model that did not answer.
func TestEnsureBenchmarkChatSidecar_AcceptsFullPathModelID(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.LocalChatHost.Enable = true
	spec, _ := llm.EffectiveChatHost(&cfg)
	want := llm.SafeArtifactBasename(spec.File)

	serve := func(t *testing.T, id string) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":` + strconv.Quote(id) + `}]}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		t.Setenv(llm.EnvChatSidecarPort, strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port))
	}

	t.Run("full path to the pinned file is adopted", func(t *testing.T) {
		serve(t, "/Users/someone/.roboticus/models/"+want)
		stop, started, err := ensureBenchmarkChatSidecar(context.Background(), &cfg)
		defer stop()
		if err != nil || started {
			t.Fatalf("a sidecar serving the pinned GGUF under its absolute path must be adopted; started=%v err=%v", started, err)
		}
	})

	t.Run("full path to a different file is refused", func(t *testing.T) {
		serve(t, "/Users/someone/.roboticus/models/some-other-model-q4_k_m.gguf")
		stop, started, err := ensureBenchmarkChatSidecar(context.Background(), &cfg)
		defer stop()
		if err == nil || started {
			t.Fatalf("a sidecar serving another GGUF must be refused even when its id is a path; started=%v err=%v", started, err)
		}
	})
}
