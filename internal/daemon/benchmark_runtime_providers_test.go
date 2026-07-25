package daemon

import (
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
// single source of, and had drifted: it never read DisabledBundledProviders at all (#335). Nothing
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
// unreachable route there costs the request path, which is the #333 outage. The two rules differ for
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
