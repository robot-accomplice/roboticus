package voice

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// A live instance (2026-12-08) failed every voice note with "voice transcribe 401: You didn't
// provide an API key". ConfigFromCore set APIKey to "" for every caller, so the OpenAI speech
// backend never sent a key, whatever the keystore held. The key must come from the keystore,
// through the same lookup names the LLM providers use.
func TestConfigFromCore_ResolvesOpenAIKeyFromKeystore(t *testing.T) {
	restore := llm.WithKeyResolver(func(name string) string {
		if name == "openai_api_key" {
			return "test-key"
		}
		return ""
	})
	defer restore()

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	cfg.Voice.STTBackend = BackendOpenAI
	if got := ConfigFromCore(cfg).APIKey; got != "test-key" {
		t.Fatalf("APIKey = %q, want the keystore's openai_api_key", got)
	}
}

// A local-only voice setup must not read a cloud key it never sends.
func TestConfigFromCore_LocalBackendsReadNoKey(t *testing.T) {
	restore := llm.WithKeyResolver(func(string) string { return "test-key" })
	defer restore()

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	cfg.Voice.STTBackend = BackendWhisperCPP
	cfg.Voice.TTSBackend = BackendPiper
	if got := ConfigFromCore(cfg).APIKey; got != "" {
		t.Fatalf("APIKey = %q for local backends, want empty", got)
	}
}

// The same instance showed no warning before the voice note failed. An OpenAI backend with no key
// in the keystore is provable without the network, so readiness must report it.
func TestCloudKeyProblems_OpenAIBackendWithoutKey(t *testing.T) {
	cfg := Config{Enabled: true, STTBackend: BackendOpenAI, TTSBackend: BackendPiper}
	problems := CloudKeyProblems(cfg)
	if len(problems) != 1 || problems[0].Role != roleSTT || problems[0].Backend != BackendOpenAI {
		t.Fatalf("want one speech-to-text problem for the keyless OpenAI backend, got %+v", problems)
	}
	cfg.APIKey = "test-key"
	if problems := CloudKeyProblems(cfg); len(problems) != 0 {
		t.Fatalf("a keyed OpenAI backend reported problems: %+v", problems)
	}
}
