package llm

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/core"
)

// The drift test that used to live here (TestSidecarChatProviderName_MatchesCoreRoutePrefix) held
// llm's copy of the bundled chat route prefix equal to core's. Both copies are gone:
// core.BundledRuntimeName is now the single declaration, core.BundledChatRoutePrefix derives from
// it and SidecarChatProviderName aliases it, so the assertion had become x == x - a test that
// cannot fail, which is worse than no test because it reads like coverage. See
// TestBundledSidecarContract (requirement 1) for what enforces the single declaration now.

// freeLoopbackPort binds and immediately releases a loopback port, returning a
// port number that (almost certainly) has nothing listening on it. Used for the
// "unreachable sidecar" path so the test never collides with a real co-located
// chat sidecar serving on DefaultChatSidecarPort (a prod/dev instance on :11436).
func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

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

// TestEffectiveChatHost_DisabledUntilEnabled pins the degrade-not-regress
// invariant: the host stays OFF unless Enable is set, regardless of the bundled
// default or a config GGUF. This is what guarantees existing installs (Enable
// defaults false) see no behavior change after the bundled default was populated.
func TestEffectiveChatHost_DisabledUntilEnabled(t *testing.T) {
	tests := []struct {
		name string
		cfg  *core.Config
	}{
		{name: "nil config -> disabled", cfg: nil},
		{name: "zero config (fresh install, Enable defaults false) -> disabled", cfg: &core.Config{}},
		{
			name: "GGUF configured but flag off -> disabled",
			cfg: &core.Config{Models: core.ModelsConfig{
				LocalChatHost: core.LocalChatHostConfig{Enable: false, GGUF: validChatGGUF},
			}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec, enabled := EffectiveChatHost(tc.cfg)
			if enabled {
				t.Fatalf("Enable is off; host must be disabled, got enabled with spec %+v", spec)
			}
			if spec.IsConfigured() {
				t.Fatalf("disabled host returned a configured spec: %+v", spec)
			}
		})
	}
}

// TestBundledChatGGUF_IsWellFormedPin guards the shipped default: it must be a
// fully-specified, real pin (commit-SHA revision + 64-hex content SHA256 + a
// positive size), not a placeholder. A malformed or accidentally-cleared default
// would silently turn the "install suggests a working local model" path into a
// dead route, so this is a hard invariant.
func TestBundledChatGGUF_IsWellFormedPin(t *testing.T) {
	s := BundledChatGGUF
	if !s.IsConfigured() {
		t.Fatalf("BundledChatGGUF must ship as a configured pin, got %+v", s)
	}
	if len(s.Revision) != 40 || !isLowerHex(s.Revision) {
		t.Errorf("Revision must be a 40-char lowercase-hex commit SHA, got %q", s.Revision)
	}
	if len(s.SHA256) != 64 || !isLowerHex(s.SHA256) {
		t.Errorf("SHA256 must be a 64-char lowercase-hex content hash, got %q", s.SHA256)
	}
	if s.Size <= 0 {
		t.Errorf("Size must be positive (pre-hash sanity check), got %d", s.Size)
	}
}

func isLowerHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return s != ""
}

// TestEffectiveChatHost_BundledDefaultActivatesOnEnable verifies that with the
// flag on and no config-supplied GGUF, the shipped BundledChatGGUF default is what
// activates the host — so accepting the install suggestion (which only sets
// Enable=true) yields a working local route without any further config.
func TestEffectiveChatHost_BundledDefaultActivatesOnEnable(t *testing.T) {
	cfg := &core.Config{Models: core.ModelsConfig{
		LocalChatHost: core.LocalChatHostConfig{Enable: true},
	}}
	spec, enabled := EffectiveChatHost(cfg)
	if !enabled {
		t.Fatal("flag on + no config GGUF must enable via the bundled default")
	}
	if spec.Repo != BundledChatGGUF.Repo || spec.SHA256 != BundledChatGGUF.SHA256 {
		t.Fatalf("expected the bundled default spec, got %+v", spec)
	}
}

// TestEffectiveChatHost_HonestDegradeWhenNoModel covers the documented
// "no chat model configured -> host disabled" path: if a build ever ships without
// a bundled default AND the operator supplies no (or only a partial) config GGUF,
// the host degrades to disabled rather than advertising a route it cannot serve.
func TestEffectiveChatHost_HonestDegradeWhenNoModel(t *testing.T) {
	orig := BundledChatGGUF
	t.Cleanup(func() { BundledChatGGUF = orig })
	BundledChatGGUF = GGUFSpec{} // simulate a build with no packaged default

	cases := map[string]core.LocalChatHostConfig{
		"flag on, no GGUF":      {Enable: true},
		"flag on, partial GGUF": {Enable: true, GGUF: core.GGUFSpecConfig{Repo: "r", Revision: "v", File: "f"}},
	}
	for name, host := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := &core.Config{Models: core.ModelsConfig{LocalChatHost: host}}
			if _, enabled := EffectiveChatHost(cfg); enabled {
				t.Fatal("with no usable model, host must degrade to disabled")
			}
		})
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
	// Against core's declaration, NOT against SidecarChatRoutingSpec's own inputs. Comparing the
	// spec to the parts it is built from is x == x: it restates the definition instead of pinning
	// it, which is how the canonical-route mirror went unguarded while a comment claimed otherwise.
	if got, want := SidecarChatRoutingSpec(), core.BundledChatCanonicalPrimary; got != want {
		t.Errorf("routing spec = %q, want %q (config repair heals models.primary to the latter)", got, want)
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
			"model": BundledChatGGUF.File,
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
	c, err := NewClient(SidecarChatProvider(freeLoopbackPort(t))) // guaranteed nothing listening
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if err := ValidateSidecarGeneration(context.Background(), c); err == nil {
		t.Fatal("expected failure when the sidecar is not reachable")
	}
}

// chatProbeServerReasoning stands in for a hybrid "thinking" model that routes its
// output through reasoning_content and returns the given (possibly empty) content.
func chatProbeServerReasoning(t *testing.T, content, reasoning string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"id":    "probe",
			"model": BundledChatGGUF.File,
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": content, "reasoning_content": reasoning},
				"finish_reason": "length",
			}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 64},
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

// The prod regression: installing Qwen3-8B (a hybrid thinking model) took the local
// route DOWN because the probe required non-empty content, but Qwen3 returns EMPTY
// content with its answer in reasoning_content (finish_reason=length, still thinking).
// A host emitting reasoning IS generating — it must validate as a LIVE route, end to
// end (proving the wire's reasoning_content is read), or every thinking GGUF from the
// Catalog kills local inference.
func TestValidateSidecarGeneration_ThinkingModelEmptyContentIsAlive(t *testing.T) {
	c := chatProbeServerReasoning(t, "", "Okay, the user wants me to reply with exactly the single word roboticus. Let me make sure I")
	if err := ValidateSidecarGeneration(context.Background(), c); err != nil {
		t.Fatalf("a thinking model emitting reasoning must validate as alive; got %v", err)
	}
}

// evaluateSidecarGenerationProbe is the liveness decision; test it directly across the
// content/reasoning matrix so the thinking-model handling is pinned independent of the
// HTTP path.
func TestEvaluateSidecarGenerationProbe(t *testing.T) {
	cases := []struct {
		name      string
		content   string
		reasoning string
		wantErr   bool
	}{
		{"non-thinking clean answer", "roboticus", "", false},
		{"thinking model, empty content + reasoning (Qwen3 prod case)", "", "Okay, let me think about roboticus...", false},
		{"thinking model, off-token content but reasoning present", "Sure thing", "reasoning about the request", false},
		{"non-thinking garbage (no token, no reasoning) fails", "I am a teapot", "", true},
		{"dead host: empty content and no reasoning fails", "", "", true},
		{"whitespace-only content and reasoning fails", "   ", "  ", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := evaluateSidecarGenerationProbe(tc.content, tc.reasoning)
			if tc.wantErr && err == nil {
				t.Errorf("expected an error for content=%q reasoning=%q", tc.content, tc.reasoning)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("expected liveness pass for content=%q reasoning=%q, got %v", tc.content, tc.reasoning, err)
			}
		})
	}
}

// IsBundledChatRoute must key on the PROVIDER, not the model token: once a model is
// pinned via the Models page, models.primary carries the real GGUF filename
// (syncBundledChatPrimary), NOT the "bundled-local" placeholder. An identity check
// that matched the placeholder token silently failed for a correctly-configured host.
func TestIsBundledChatRoute(t *testing.T) {
	cases := []struct {
		name  string
		route string
		want  bool
	}{
		{"real pinned GGUF filename under bundled provider", SidecarChatProviderName + "/qwen2.5-7b-instruct-q4_k_m.gguf", true},
		{"bundled-local placeholder route", SidecarChatRoutingSpec(), true},
		{"cloud route is not the bundled host", "deepseek/deepseek-chat", false},
		{"bare provider without a model is not a route", SidecarChatProviderName, false},
		{"empty spec", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsBundledChatRoute(tc.route); got != tc.want {
				t.Errorf("IsBundledChatRoute(%q) = %v, want %v", tc.route, got, tc.want)
			}
		})
	}
}
