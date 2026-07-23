package core

import (
	"fmt"
	"strings"
)

// Coherence validators reject configs whose individually-valid fields cannot work
// together — as opposed to the field-level checks in config_validation.go. The first
// such rule guards the v1.6.0 littlelamb footgun; future cross-field rules belong here.

// BundledChatRoutePrefix is the provider prefix identifying a route served by the
// bundled llama.cpp chat sidecar (models.local_chat_host). Single source of truth in
// core; internal/llm.SidecarChatProviderName must equal the un-slashed form (asserted
// by a drift test in internal/llm) — core cannot import llm (llm imports core).
const BundledChatRoutePrefix = "bundled-llama.cpp/"

// LegacyBundledChatRoutePrefix is the pre-migration prefix still accepted on read
// (config_repair migrates it to BundledChatRoutePrefix).
const LegacyBundledChatRoutePrefix = "bundled-chat/"

// isBundledChatRoute reports whether a route spec is served by the bundled chat host.
func isBundledChatRoute(spec string) bool {
	s := strings.TrimSpace(spec)
	return strings.HasPrefix(s, BundledChatRoutePrefix) || strings.HasPrefix(s, LegacyBundledChatRoutePrefix)
}

// WhisperSidecarSpecConfigured mirrors voice.WhisperSpec.IsConfigured's condition exactly:
// Repo + File + SHA256 are always required, plus either Revision (HuggingFace) or URL
// (an alternative source) to locate the bytes, plus ModelName for transcript forensics.
// core cannot import internal/voice (voice imports core), so this is a duplicated
// single source of truth on the core side rather than a call to the real method. This
// condition MUST stay in sync with voice.WhisperSpec.IsConfigured -
// TestWhisperSidecarSpecConfigured_MatchesVoiceIsConfigured (internal/voice, which
// already imports core) asserts the two agree across representative field
// combinations, the same drift-guard shape as
// TestSidecarChatProviderName_MatchesCoreRoutePrefix (internal/llm) uses for
// BundledChatRoutePrefix below.
func WhisperSidecarSpecConfigured(repo, revision, file, sha256, url, modelName string) bool {
	locatable := strings.TrimSpace(revision) != "" || strings.TrimSpace(url) != ""
	return strings.TrimSpace(repo) != "" &&
		strings.TrimSpace(file) != "" &&
		strings.TrimSpace(sha256) != "" &&
		locatable &&
		strings.TrimSpace(modelName) != ""
}

// validateVoiceCoherence rejects a whisper sidecar that is enabled but not usably
// pinned - the whisper-sidecar analogue of validateModelsCoherence's bundled-chat rule:
// same failure class (an enabled-but-unconfigured runtime dependency), same fix (fail
// at config-validate time instead of a runtime timeout when the sidecar can't
// provision). A disabled sidecar with an unconfigured spec is the ordinary "no whisper
// sidecar" state and is not an error.
func (c *Config) validateVoiceCoherence() error {
	v := c.Voice
	if !v.WhisperSidecarEnable {
		return nil
	}
	if WhisperSidecarSpecConfigured(v.WhisperSidecarRepo, v.WhisperSidecarRevision, v.WhisperSidecarFile, v.WhisperSidecarSHA256, v.WhisperSidecarURL, v.WhisperSidecarModelName) {
		return nil
	}

	var missing []string
	if strings.TrimSpace(v.WhisperSidecarRepo) == "" {
		missing = append(missing, "voice.whisper_sidecar_repo")
	}
	if strings.TrimSpace(v.WhisperSidecarFile) == "" {
		missing = append(missing, "voice.whisper_sidecar_file")
	}
	if strings.TrimSpace(v.WhisperSidecarSHA256) == "" {
		missing = append(missing, "voice.whisper_sidecar_sha256")
	}
	if strings.TrimSpace(v.WhisperSidecarRevision) == "" && strings.TrimSpace(v.WhisperSidecarURL) == "" {
		missing = append(missing, "voice.whisper_sidecar_revision (or voice.whisper_sidecar_url)")
	}
	if strings.TrimSpace(v.WhisperSidecarModelName) == "" {
		missing = append(missing, "voice.whisper_sidecar_model_name")
	}
	return fmt.Errorf("%w: [voice].whisper_sidecar_enable is true but the pinned whisper spec is not configured; set %s", ErrConfig, strings.Join(missing, ", "))
}

// validateModelsCoherence rejects a routing config that names the bundled chat host on
// a primary or fallback route while that host is not enabled — the exact v1.6.0
// littlelamb footgun (primary=bundled route, local_chat_host.enable=false), which
// previously degraded silently to a fallback/floor and cost a 600s soak timeout. Fail
// fast + loud instead. GGUF configuration is intentionally NOT checked here: an empty
// GGUF is valid at config time (the release package-default supplies one), so requiring
// it would brick a legitimate enable=true config; whether a resolvable model exists is a
// runtime concern. Keyless CLOUD fallbacks are out of scope (roadmap #298). Synthetic
// bundled/ollama providers are intentionally not checked against c.Providers (they are
// not keys there).
func (c *Config) validateModelsCoherence() error {
	routes := append([]string{c.Models.Primary}, c.Models.Fallback...)
	for _, spec := range routes {
		if isBundledChatRoute(spec) && !c.Models.LocalChatHost.Enable {
			return fmt.Errorf("%w: route %q names the bundled chat host but [models.local_chat_host].enable is false; set it true (or choose a different route)", ErrConfig, spec)
		}
	}
	return nil
}
