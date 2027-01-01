package llm

import (
	"fmt"
	"testing"

	"roboticus/internal/core"
)

// The bundled floor is the route the chain falls back to when the primary fails. When the
// primary already IS the bundled chat sidecar under another provider name, the floor adds a
// second attempt at the server that just failed. loyd ran this shape (primary local-chat ->
// 127.0.0.1:11436, floor bundled-llama.cpp -> 127.0.0.1:11436): a failed turn hit the same
// sidecar twice and reported a fallback that was no fallback (loyd RCA, 2026-11-24).
func TestProvidersFromConfig_FloorIsNotAddedWhenTheChainAlreadyRoutesToTheSidecar(t *testing.T) {
	t.Setenv(EnvChatSidecarPort, "")
	for _, host := range []string{SidecarHost, "localhost"} {
		t.Run(host, func(t *testing.T) {
			cfg := core.DefaultConfig()
			cfg.Providers = map[string]core.ProviderConfig{
				"local-chat": {URL: fmt.Sprintf("http://%s:%d/", host, DefaultChatSidecarPort), Format: "openai", IsLocal: true},
			}
			cfg.Models.Primary = "local-chat/gemma-4-12b-it-q4"
			cfg.Models.Fallback = nil
			cfg.Models.LocalChatHost = core.LocalChatHostConfig{Enable: true}

			_, fb := ProvidersFromConfig(&cfg)
			for _, f := range fb {
				if IsBundledChatRoute(f) {
					t.Fatalf("floor %q duplicates the primary's sidecar; fallbacks = %v", f, fb)
				}
			}
		})
	}
}

// The floor still exists for its real job: a primary on ANOTHER server must keep the local
// sidecar as its last resort.
func TestProvidersFromConfig_FloorIsKeptWhenThePrimaryIsAnotherServer(t *testing.T) {
	t.Setenv(EnvChatSidecarPort, "")
	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{
		"local-qwen": {URL: "http://127.0.0.1:8080", Format: "openai", IsLocal: true},
	}
	cfg.Models.Primary = "local-qwen/qwen2.5-7b-instruct"
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{Enable: true}

	_, fb := ProvidersFromConfig(&cfg)
	for _, f := range fb {
		if IsBundledChatRoute(f) {
			return
		}
	}
	t.Fatalf("a primary on another server must keep the bundled floor; fallbacks = %v", fb)
}
