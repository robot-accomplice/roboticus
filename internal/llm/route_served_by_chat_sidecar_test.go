package llm

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// RouteServedByChatSidecar is the config-level twin of Service.RouteServedByLocalChatHost, for
// callers that hold a config but no Service (boot preflight, /status). It must answer from the
// ENDPOINT, as the Service form does, for the reason KOP-418 records: vince and arnold declare the
// sidecar as [providers.local-qwen], so a name gate reads false on every turn.
func TestRouteServedByChatSidecar(t *testing.T) {
	port := SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)
	cfg := &core.Config{Providers: map[string]core.ProviderConfig{
		"local-qwen":     {URL: SidecarBaseURL(port), IsLocal: true},
		"localhost-name": {URL: fmt.Sprintf("http://localhost:%d/v1", port), IsLocal: true},
		"other-local":    {URL: SidecarBaseURL(port + 1), IsLocal: true},
		"remote":         {URL: "https://api.example.com/v1"},
	}}
	cases := []struct {
		route string
		want  bool
	}{
		// The production naming the old gate got wrong.
		{"local-qwen/qwen3.5-9b.gguf", true},
		{"localhost-name/m", true},
		// The synthetic bundled provider is not a cfg.Providers entry: ProvidersFromConfig injects
		// it at the sidecar URL, so its name alone identifies it.
		{SidecarChatProviderName + "/m.gguf", true},
		{"other-local/m", false},
		{"remote/m", false},
		{"unknown/m", false},
		{"", false},
	}
	for _, c := range cases {
		if got := RouteServedByChatSidecar(cfg, c.route); got != c.want {
			t.Errorf("RouteServedByChatSidecar(%q) = %v, want %v", c.route, got, c.want)
		}
	}

	// A cfg entry that takes the bundled NAME but points elsewhere is not the sidecar: the
	// endpoint decides, in both directions.
	cfg.Providers[SidecarChatProviderName] = core.ProviderConfig{URL: "https://api.example.com/v1"}
	if RouteServedByChatSidecar(cfg, SidecarChatProviderName+"/m") {
		t.Error("a provider named like the bundled host but pointing at a remote URL must not count as the sidecar")
	}
}

// KOP-418 site 1. Boot preflight runs in daemon.New, BEFORE startChatSidecar. For a primary that
// names the sidecar under an operator name, the endpoint probe therefore always fails: the operator
// got a false "not reachable" warning on every boot, and the check that matters (is the GGUF on
// disk?) never ran.
func TestPreflightPrimary_OperatorNamedSidecarIsCheckedAsTheSidecar(t *testing.T) {
	port := SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)
	cfg := bundledCfg("local-qwen/qwen3.5-9b.gguf")
	cfg.Providers["local-qwen"] = core.ProviderConfig{URL: SidecarBaseURL(port), IsLocal: true}
	always := func(string) bool { return true }
	never := func(string) bool { return false }

	if w := PreflightPrimaryModel(cfg, always, never); len(w) != 0 {
		t.Fatalf("sidecar not yet started at boot must not warn about reachability, got %v", w)
	}
	w := PreflightPrimaryModel(cfg, never, never)
	if len(w) == 0 || !strings.Contains(strings.ToLower(w[0]), "artifact") {
		t.Fatalf("missing sidecar GGUF must warn about the artifact, got %v", w)
	}

	// The host is NOT enabled: no sidecar will start, so whatever listens on that port is the
	// operator's own server, and the endpoint probe is the right check.
	cfg.Models.LocalChatHost.Enable = false
	if w := PreflightPrimaryModel(cfg, always, never); len(w) == 0 {
		t.Fatal("with the chat host disabled, a dead endpoint must still warn")
	}
}
