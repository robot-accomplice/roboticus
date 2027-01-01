package llm

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

func bundledCfg(primary string) *core.Config {
	return &core.Config{
		Models: core.ModelsConfig{
			Primary:       primary,
			LocalChatHost: core.LocalChatHostConfig{Enable: true},
		},
		Providers: map[string]core.ProviderConfig{},
	}
}

// The gemma-4-12b prod failure: primary named a bundled GGUF absent from disk, so
// every turn silently fell through to cloud. Preflight must surface it loudly.
func TestPreflightPrimary_BundledArtifactMissing(t *testing.T) {
	cfg := bundledCfg(BundledRuntimeName + "/gemma-4-12b-it-qat-q4_0.gguf")
	always := func(string) bool { return true }
	never := func(string) bool { return false }

	if w := PreflightPrimaryModel(cfg, always, always); len(w) != 0 {
		t.Fatalf("present artifact must be healthy, got %v", w)
	}
	w := PreflightPrimaryModel(cfg, never, always)
	if len(w) == 0 || !strings.Contains(strings.ToLower(w[0]), "artifact") {
		t.Fatalf("absent bundled artifact must warn about the missing artifact, got %v", w)
	}
}

// The mlx-at-dead-port prod failure: primary named a local endpoint provider not
// listening, stalling every turn to the per-provider timeout before falling back.
func TestPreflightPrimary_LocalEndpointUnreachable(t *testing.T) {
	cfg := &core.Config{
		Models:    core.ModelsConfig{Primary: "mlx/some-model"},
		Providers: map[string]core.ProviderConfig{"mlx": {URL: "http://127.0.0.1:11500", IsLocal: true}},
	}
	reachable := func(string) bool { return true }
	dead := func(string) bool { return false }

	if w := PreflightPrimaryModel(cfg, reachable, reachable); len(w) != 0 {
		t.Fatalf("reachable local endpoint must be healthy, got %v", w)
	}
	w := PreflightPrimaryModel(cfg, reachable, dead)
	if len(w) == 0 || !strings.Contains(strings.ToLower(w[0]), "reachable") {
		t.Fatalf("dead local endpoint must warn about reachability, got %v", w)
	}
}

// A cloud provider's reachability is the circuit breaker's job, not a boot probe —
// the endpoint check must not fire for a non-local provider.
func TestPreflightPrimary_CloudProviderNotProbed(t *testing.T) {
	cfg := &core.Config{
		Models:    core.ModelsConfig{Primary: "deepseek/deepseek-v4-flash"},
		Providers: map[string]core.ProviderConfig{"deepseek": {URL: "https://api.deepseek.com", IsLocal: false}},
	}
	dead := func(string) bool { return false }
	if w := PreflightPrimaryModel(cfg, dead, dead); len(w) != 0 {
		t.Fatalf("cloud provider must not be endpoint-probed at boot, got %v", w)
	}
}

func TestPreflightPrimary_UnconfiguredProviderAndEmpty(t *testing.T) {
	always := func(string) bool { return true }

	unconfigured := &core.Config{
		Models:    core.ModelsConfig{Primary: "moonshot/kimi-k3"},
		Providers: map[string]core.ProviderConfig{},
	}
	if w := PreflightPrimaryModel(unconfigured, always, always); len(w) == 0 ||
		!strings.Contains(strings.ToLower(w[0]), "not configured") {
		t.Fatalf("primary naming an unconfigured provider must warn, got %v", w)
	}

	empty := &core.Config{Models: core.ModelsConfig{Primary: "  "}}
	if w := PreflightPrimaryModel(empty, always, always); len(w) == 0 {
		t.Fatalf("empty primary must warn, got %v", w)
	}
}
