package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/core"
)

// validChatGGUF is a fully-specified spec used to drive the "configured" path.
// The values are placeholders — EffectiveChatHost only checks that the spec is
// fully populated (it never downloads in these tests).
var validChatGGUF = core.GGUFSpecConfig{
	Repo:     "example/some-chat-gguf",
	Revision: "0123456789abcdef0123456789abcdef01234567",
	File:     "some-chat.Q4_K_M.gguf",
	SHA256:   "deadbeef",
	Size:     123,
}

func TestEffectiveChatHost_DisabledByDefault(t *testing.T) {
	tests := []struct {
		name        string
		cfg         *core.Config
		wantEnabled bool
	}{
		{
			name:        "nil config -> disabled",
			cfg:         nil,
			wantEnabled: false,
		},
		{
			name:        "zero config (fresh install) -> disabled",
			cfg:         &core.Config{},
			wantEnabled: false,
		},
		{
			name: "flag on but no GGUF configured -> disabled (documented no-model path)",
			cfg: &core.Config{Models: core.ModelsConfig{
				LocalChatHost: core.LocalChatHostConfig{Enable: true},
			}},
			wantEnabled: false,
		},
		{
			name: "GGUF configured but flag off -> disabled",
			cfg: &core.Config{Models: core.ModelsConfig{
				LocalChatHost: core.LocalChatHostConfig{Enable: false, GGUF: validChatGGUF},
			}},
			wantEnabled: false,
		},
		{
			name: "partial GGUF (missing sha) + flag on -> disabled",
			cfg: &core.Config{Models: core.ModelsConfig{
				LocalChatHost: core.LocalChatHostConfig{
					Enable: true,
					GGUF:   core.GGUFSpecConfig{Repo: "r", Revision: "v", File: "f"},
				},
			}},
			wantEnabled: false,
		},
		{
			name: "flag on AND full GGUF configured -> enabled",
			cfg: &core.Config{Models: core.ModelsConfig{
				LocalChatHost: core.LocalChatHostConfig{Enable: true, GGUF: validChatGGUF},
			}},
			wantEnabled: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec, enabled := EffectiveChatHost(tc.cfg)
			if enabled != tc.wantEnabled {
				t.Fatalf("enabled = %v, want %v", enabled, tc.wantEnabled)
			}
			if enabled && !spec.IsConfigured() {
				t.Fatalf("enabled host returned an unconfigured spec: %+v", spec)
			}
			if !enabled && spec.IsConfigured() {
				t.Fatalf("disabled host returned a configured spec: %+v", spec)
			}
		})
	}
}

func TestEffectiveChatHost_BundledDefaultActivatesWhenPopulated(t *testing.T) {
	// The operator seam: with the flag on and no config-supplied GGUF, the
	// BundledChatGGUF package default decides activation. It ships empty (disabled)
	// and activates only once populated.
	cfg := &core.Config{Models: core.ModelsConfig{
		LocalChatHost: core.LocalChatHostConfig{Enable: true},
	}}

	if _, enabled := EffectiveChatHost(cfg); enabled {
		t.Fatal("with empty BundledChatGGUF and no config GGUF, host must be disabled")
	}

	orig := BundledChatGGUF
	t.Cleanup(func() { BundledChatGGUF = orig })
	BundledChatGGUF = GGUFSpec{
		Repo: "example/bundled", Revision: "rev", File: "m.gguf", SHA256: "abc", Size: 1,
	}
	spec, enabled := EffectiveChatHost(cfg)
	if !enabled {
		t.Fatal("with BundledChatGGUF populated and flag on, host must be enabled")
	}
	if spec.Repo != "example/bundled" {
		t.Fatalf("expected bundled default spec, got %+v", spec)
	}
}

func TestEffectiveChatHost_ConfigSpecOverridesBundledDefault(t *testing.T) {
	orig := BundledChatGGUF
	t.Cleanup(func() { BundledChatGGUF = orig })
	BundledChatGGUF = GGUFSpec{Repo: "pkg/default", Revision: "r", File: "f", SHA256: "s", Size: 1}

	cfg := &core.Config{Models: core.ModelsConfig{
		LocalChatHost: core.LocalChatHostConfig{Enable: true, GGUF: validChatGGUF},
	}}
	spec, enabled := EffectiveChatHost(cfg)
	if !enabled {
		t.Fatal("host should be enabled")
	}
	if spec.Repo != validChatGGUF.Repo {
		t.Fatalf("config spec should win over the bundled default; got %+v", spec)
	}
}

func TestSidecarChatProvider_ShapeAndRoutingSpec(t *testing.T) {
	p := SidecarChatProvider(DefaultChatSidecarPort)
	if p.Name != SidecarChatProviderName {
		t.Errorf("name = %q", p.Name)
	}
	if !p.IsLocal {
		t.Error("chat host must be a LOCAL provider")
	}
	if p.Format != FormatOpenAI {
		t.Errorf("format = %q, want openai", p.Format)
	}
	if p.ChatPath != sidecarChatCompletionsPath {
		t.Errorf("chat path = %q, want %q", p.ChatPath, sidecarChatCompletionsPath)
	}
	if p.URL != SidecarBaseURL(DefaultChatSidecarPort) {
		t.Errorf("url = %q", p.URL)
	}
	// The embedder and chat sidecars must not collide on a port.
	if DefaultChatSidecarPort == DefaultSidecarPort {
		t.Fatal("chat sidecar port must differ from the embedder sidecar port")
	}
	if got, want := SidecarChatRoutingSpec(), SidecarChatProviderName+"/"+SidecarChatModelName; got != want {
		t.Errorf("routing spec = %q, want %q", got, want)
	}
}

// chatProbeServer stands in for llama-server's OpenAI-compatible chat endpoint,
// returning the supplied content in a minimal OpenAI envelope.
func chatProbeServer(t *testing.T, content string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sidecarChatCompletionsPath {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		resp := map[string]any{
			"id":    "probe",
			"model": SidecarChatModelName,
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 1},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(&Provider{
		Name:     SidecarChatProviderName,
		URL:      srv.URL,
		Format:   FormatOpenAI,
		ChatPath: sidecarChatCompletionsPath,
		IsLocal:  true,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return c
}

func TestValidateSidecarGeneration_PassesWhenModelGenerates(t *testing.T) {
	c := chatProbeServer(t, "roboticus")
	if err := ValidateSidecarGeneration(context.Background(), c); err != nil {
		t.Fatalf("expected pass, got %v", err)
	}
}

func TestValidateSidecarGeneration_PassesCaseInsensitively(t *testing.T) {
	c := chatProbeServer(t, "Roboticus.")
	if err := ValidateSidecarGeneration(context.Background(), c); err != nil {
		t.Fatalf("expected pass, got %v", err)
	}
}

func TestValidateSidecarGeneration_FailsOnEmptyContent(t *testing.T) {
	c := chatProbeServer(t, "")
	if err := ValidateSidecarGeneration(context.Background(), c); err == nil {
		t.Fatal("expected failure on empty generation (process up but not generating)")
	}
}

func TestValidateSidecarGeneration_FailsOnOffPromptOutput(t *testing.T) {
	c := chatProbeServer(t, "I am a teapot")
	if err := ValidateSidecarGeneration(context.Background(), c); err == nil {
		t.Fatal("expected failure when output lacks the requested token")
	}
}

func TestValidateSidecarGeneration_FailsOnTransportError(t *testing.T) {
	c, err := NewClient(SidecarChatProvider(DefaultChatSidecarPort)) // nothing listening
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if err := ValidateSidecarGeneration(context.Background(), c); err == nil {
		t.Fatal("expected failure when the sidecar is not reachable")
	}
}
