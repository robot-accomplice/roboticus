package configcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestBuildConfigTOML_Ollama(t *testing.T) {
	out := buildConfigTOML("TestBot", "ollama", "")
	if !strings.Contains(out, `name = "TestBot"`) {
		t.Errorf("expected agent name in config, got:\n%s", out)
	}
	if !strings.Contains(out, `primary = "llama3.2"`) {
		t.Error("expected llama3.2 as primary model for ollama")
	}
	if !strings.Contains(out, `is_local = true`) {
		t.Error("expected is_local = true for ollama")
	}
	if !strings.Contains(out, `[providers.ollama]`) {
		t.Error("expected [providers.ollama] section")
	}
}

func TestBuildConfigTOML_OpenAI(t *testing.T) {
	out := buildConfigTOML("Agent", "openai", "sk-test-key")
	if !strings.Contains(out, `primary = "gpt-4o"`) {
		t.Error("expected gpt-4o as primary model for openai")
	}
	if !strings.Contains(out, `[providers.openai]`) {
		t.Error("expected [providers.openai] section")
	}
	if !strings.Contains(out, `api_key_ref = "openai_api_key"`) {
		t.Error("expected openai_api_key keystore ref")
	}
	if strings.Contains(out, "sk-test-key") {
		t.Error("config output must not include raw API key")
	}
	if !strings.Contains(out, "keystore entry openai_api_key") {
		t.Error("expected keystore storage comment in output")
	}
}

func TestBuildConfigTOML_Anthropic(t *testing.T) {
	out := buildConfigTOML("Claude", "anthropic", "sk-ant-xxx")
	if !strings.Contains(out, `format = "anthropic"`) {
		t.Error("expected anthropic format")
	}
	if !strings.Contains(out, `api_key_ref = "anthropic_api_key"`) {
		t.Error("expected anthropic_api_key keystore ref")
	}
	if strings.Contains(out, "sk-ant-xxx") {
		t.Error("config output must not include raw API key")
	}
	if !strings.Contains(out, "keystore entry anthropic_api_key") {
		t.Error("expected keystore storage comment in output")
	}
}

func TestBuildConfigTOML_NoAPIKey(t *testing.T) {
	out := buildConfigTOML("Bot", "openai", "")
	// Should NOT contain the API key comment section.
	if strings.Contains(out, "keystore entry openai_api_key") {
		t.Error("should not include API key comment when key is empty")
	}
}

func TestBuildConfigTOML_DeepSeek(t *testing.T) {
	out := buildConfigTOML("Deep", "deepseek", "sk-deepseek")
	if !strings.Contains(out, `primary = "deepseek/deepseek-v4-flash"`) {
		t.Error("expected provider-qualified current DeepSeek primary model")
	}
	if !strings.Contains(out, `[providers.deepseek]`) {
		t.Error("expected [providers.deepseek] section")
	}
	if !strings.Contains(out, `url = "https://api.deepseek.com"`) {
		t.Error("expected DeepSeek base URL")
	}
	if !strings.Contains(out, `chat_path = "/chat/completions"`) {
		t.Error("expected DeepSeek chat completions path")
	}
	if !strings.Contains(out, `api_key_ref = "deepseek_api_key"`) {
		t.Error("expected deepseek_api_key keystore ref")
	}
	if !strings.Contains(out, `[providers.deepseek.behavior]`) ||
		!strings.Contains(out, `require_reasoning_content_for_tool_calls = true`) ||
		!strings.Contains(out, `reject_required_tool_choice = true`) {
		t.Error("expected DeepSeek thinking-mode replay behavior profile")
	}
	if strings.Contains(out, "sk-deepseek") {
		t.Error("config output must not include raw DeepSeek API key")
	}
}

// TestSetupConfig_LocalChatHostEnabledRoundTrips proves that accepting the local
// chat suggestion produces VALID TOML that round-trips through the real config
// loader to an EffectiveChatHost-enabled config pinned to the SELECTED model — so a
// fresh install actually gets a working, hardware-appropriate local chat route, not
// just a string that looks right.
func TestSetupConfig_LocalChatHostEnabledRoundTrips(t *testing.T) {
	// A representative selection (what SelectChatModel returns for a 16GB machine).
	choice := llm.SelectChatModel(16 * llm.GiB).GGUF
	content := buildConfigTOML("Bot", "ollama", "") + localChatHostTOML(&choice)
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := core.LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("generated config must be valid TOML: %v\n%s", err, content)
	}
	if !cfg.Models.LocalChatHost.Enable {
		t.Fatalf("local_chat_host.enable should round-trip to true, got %+v", cfg.Models.LocalChatHost)
	}
	// The selected pin must round-trip verbatim, and EffectiveChatHost must use it.
	if cfg.Models.LocalChatHost.GGUF.SHA256 != choice.SHA256 || cfg.Models.LocalChatHost.GGUF.Repo != choice.Repo {
		t.Fatalf("selected GGUF pin must round-trip; got %+v want %+v", cfg.Models.LocalChatHost.GGUF, choice)
	}
	spec, enabled := llm.EffectiveChatHost(&cfg)
	if !enabled {
		t.Fatal("accepted suggestion must yield an enabled chat host")
	}
	if spec.SHA256 != choice.SHA256 {
		t.Fatalf("enabled host must serve the selected model; got %+v want %+v", spec, choice)
	}
}

// TestSetupConfig_LocalChatHostDeclined verifies declining writes no host block
// and leaves the host disabled (degrade-not-regress for users who say no).
func TestSetupConfig_LocalChatHostDeclined(t *testing.T) {
	content := buildConfigTOML("Bot", "ollama", "") + localChatHostTOML(nil)
	if strings.Contains(content, "local_chat_host") {
		t.Errorf("declined suggestion must not write a local_chat_host block:\n%s", content)
	}
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := core.LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("config must be valid TOML: %v", err)
	}
	if _, enabled := llm.EffectiveChatHost(&cfg); enabled {
		t.Error("declined suggestion must leave the chat host disabled")
	}
}

func TestBuildConfigTOML_AdditionalBundledCloudProviders(t *testing.T) {
	tests := []struct {
		provider string
		want     []string
	}{
		{
			provider: "google",
			want: []string{
				`primary = "google/gemini-3.1-pro-preview"`,
				`[providers.google]`,
				`format = "google"`,
				`api_key_ref = "google_api_key"`,
			},
		},
		{
			provider: "moonshot",
			want: []string{
				`primary = "moonshot/kimi-k2.5"`,
				`[providers.moonshot]`,
				`chat_path = "/v1/chat/completions"`,
				`api_key_ref = "moonshot_api_key"`,
			},
		},
		{
			provider: "openrouter",
			want: []string{
				`primary = "openrouter/google/gemini-3.1-pro-preview"`,
				`[providers.openrouter]`,
				`auth_header = "Authorization"`,
				`api_key_ref = "openrouter_api_key"`,
			},
		},
		{
			provider: "venice",
			want: []string{
				`primary = "venice/zai-org-glm-5.1"`,
				`[providers.venice]`,
				`url = "https://api.venice.ai/api/v1"`,
				`chat_path = "/chat/completions"`,
				`api_key_ref = "venice_api_key"`,
			},
		},
	}
	for _, tc := range tests {
		out := buildConfigTOML("Cloud", tc.provider, "")
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s config missing %q:\n%s", tc.provider, want, out)
			}
		}
	}
}

// TestBuildConfigTOML_Bundled pins the local-first default: 'bundled' routes the
// primary to the bundled llama.cpp chat sidecar with no [providers.*] block and no
// API key (the synthetic loopback sidecar). The whole point of the bundled sidecar
// is local-first onboarding with no Ollama and no key.
func TestBuildConfigTOML_Bundled(t *testing.T) {
	out := buildConfigTOML("Neufreund", "bundled", "")
	if !strings.Contains(out, `primary = "bundled-llama.cpp/`) {
		t.Errorf("bundled setup must route primary to the bundled chat sidecar; got:\n%s", out)
	}
	// #2: the primary must name the REAL floor model, never the "bundled-local"
	// placeholder the operator should never see (IsBundledChatRoute keys on the prefix).
	if strings.Contains(out, "bundled-local") {
		t.Errorf("bundled setup must name the real model, not the bundled-local placeholder; got:\n%s", out)
	}
	if strings.Contains(out, "[providers.") {
		t.Errorf("bundled setup must not write a [providers.*] block (synthetic sidecar); got:\n%s", out)
	}
	if strings.Contains(out, "api_key") {
		t.Errorf("bundled setup must not reference an API key; got:\n%s", out)
	}
}

// KOP-390: `roboticus setup personality --check` reports misplaced/unknown keys with file, table, and
// key and exits non-zero; clean personality files exit zero.
func TestSetupPersonalityCheck_ReportsMisplacedKeysAndExitsNonZero(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, ".roboticus", "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "OPERATOR.toml"), []byte("[preferences]\ncontext = \"misplaced\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_HOME", filepath.Join(home, ".roboticus"))

	var outBuf, errBuf strings.Builder
	setupPersonalityCmd.SetOut(&outBuf)
	setupPersonalityCmd.SetErr(&errBuf)
	setupPersonalityCheck = true
	t.Cleanup(func() {
		setupPersonalityCheck = false
		setupPersonalityCmd.SetOut(nil)
		setupPersonalityCmd.SetErr(nil)
	})

	err := setupPersonalityCmd.RunE(setupPersonalityCmd, nil)
	if err == nil {
		t.Fatal("expected non-zero error for misplaced TOML key, got nil")
	}
	stderr := errBuf.String()
	for _, want := range []string{"OPERATOR.toml", "[preferences]", "context"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q; got:\n%s", want, stderr)
		}
	}

	// Fix OPERATOR.toml and verify --check now exits zero.
	if err := os.WriteFile(filepath.Join(ws, "OPERATOR.toml"), []byte("context = \"top level\"\n[preferences]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if err := setupPersonalityCmd.RunE(setupPersonalityCmd, nil); err != nil {
		t.Fatalf("expected nil error on clean personality files, got: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "OK") {
		t.Errorf("expected OK on stdout, got: %q", outBuf.String())
	}
}
