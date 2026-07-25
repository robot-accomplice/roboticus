package llm

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestProvidersFromConfig_ChatProviderHonorsEnvPort pins the fix for the chat-sidecar port
// divergence: the bundled-llama.cpp PROVIDER (what inference dials) must use the SAME env-resolved
// port the sidecar is spawned/validated on (ROBOTICUS_CHAT_SIDECAR_PORT). Before the fix it
// hardcoded 11436, so a co-located instance with a custom port routed inference to the wrong
// port -> connection refused (masked only when prod's default-port host happened to answer).
func TestProvidersFromConfig_ChatProviderHonorsEnvPort(t *testing.T) {
	t.Setenv(EnvChatSidecarPort, "19797")
	cfg := core.DefaultConfig()
	cfg.Models.LocalChatHost.Enable = true

	providers, _ := ProvidersFromConfig(&cfg)
	var chat *Provider
	for i := range providers {
		if providers[i].Name == SidecarChatProviderName {
			chat = &providers[i]
		}
	}
	if chat == nil {
		t.Fatal("bundled-llama.cpp provider not built (LocalChatHost.Enable=true should enable it)")
	}
	if !strings.Contains(chat.URL, "19797") {
		t.Errorf("chat provider must dial the env-configured port 19797 (matching the sidecar), got %q", chat.URL)
	}
	if strings.Contains(chat.URL, "11436") {
		t.Errorf("chat provider must NOT dial the hardcoded default when an env port is set, got %q", chat.URL)
	}
}
