package core

import (
	"fmt"
	"strings"
)

// EffectiveNoReasoning reports whether listen turns suppress hidden thinking on
// local hybrid-reasoning models (enable_thinking=false). Defaults to true so
// spoken replies stay responsive; set listen.no_reasoning = false to allow full
// reasoning on voice turns.
func (c ListenConfig) EffectiveNoReasoning() bool {
	if c.NoReasoning == nil {
		return true
	}
	return *c.NoReasoning
}

// validateSecurityAuthorities checks the three claim-authority config strings
// (security.allowlist_authority / trusted_authority / api_authority) each name a
// known authority. Settable names come from the single source
// ValidAuthorityNames(); unlike the ceiling, the top authority (Operator) is
// allowed here. Empty (unset) fields pass — they default to the hardcoded levels
// at resolve time. Unknown values that survive into Validate() fail loud rather
// than being silently coerced; the load path heals legacy values first (see
// healSecurityAuthorities) so existing TOMLs do not newly brick.
func (c *Config) validateSecurityAuthorities() error {
	fields := []struct {
		name  string
		value string
	}{
		{"allowlist_authority", c.Security.AllowlistAuthority},
		{"trusted_authority", c.Security.TrustedAuthority},
		{"api_authority", c.Security.APIAuthority},
	}
	for _, f := range fields {
		if f.value == "" {
			continue
		}
		if _, ok := ParseAuthorityLevel(f.value); !ok {
			return fmt.Errorf("%w: security.%s must be one of %s; got %q",
				ErrConfig, f.name, strings.Join(ValidAuthorityNames(), ", "), f.value)
		}
	}
	seenPeers := make(map[string]struct{}, len(c.A2A.Peers))
	for i, peer := range c.A2A.Peers {
		name := strings.ToLower(strings.TrimSpace(peer.Name))
		if name == "" {
			return fmt.Errorf("%w: a2a.peers[%d].name must not be empty", ErrConfig, i)
		}
		if _, dup := seenPeers[name]; dup {
			return fmt.Errorf("%w: duplicate a2a.peers name %q", ErrConfig, peer.Name)
		}
		seenPeers[name] = struct{}{}
		if strings.TrimSpace(peer.URL) == "" {
			return fmt.Errorf("%w: a2a.peers[%q].url must not be empty", ErrConfig, peer.Name)
		}
		if ceil := strings.ToLower(strings.TrimSpace(peer.AuthorityCeiling)); ceil != "" && ceil != "peer" && ceil != "operator" {
			return fmt.Errorf("%w: a2a.peers[%q].authority_ceiling must be \"peer\" or \"operator\"; got %q", ErrConfig, peer.Name, peer.AuthorityCeiling)
		}
	}
	return nil
}

// EffectiveAuthority resolves the default microphone authority ("external", "peer", or "operator")
// used when speaker verification is disabled or no speakers are enrolled yet.
func (c ListenConfig) EffectiveAuthority() string {
	switch strings.ToLower(strings.TrimSpace(c.Authority)) {
	case "operator":
		return "operator"
	case "peer":
		return "peer"
	default:
		return "external"
	}
}

// ListenSpeakerConfig configures optional local voiceprint speaker verification
// for the always-on microphone channel. All settings are hot-reloadable.
type ListenSpeakerConfig struct {
	// Enabled turns on local voiceprint verification per wake-hit utterance.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// UnknownAuthority sets the authority for unrecognized speakers: "drop" (ignore),
	// "external" (default, chat-only with tools omitted), "peer", or "operator".
	UnknownAuthority string `json:"unknown_authority,omitempty" toml:"unknown_authority" mapstructure:"unknown_authority"`
	// KnownAuthority sets the default authority for matched/enrolled speakers:
	// "operator" (default), "peer", or "external". Individual voiceprints may override this.
	KnownAuthority string `json:"known_authority,omitempty" toml:"known_authority" mapstructure:"known_authority"`
	// MinSimilarity is the cosine similarity threshold in (0, 1] required to match
	// an enrolled speaker voiceprint (0 uses DefaultListenSpeakerMinSimilarity = 0.72).
	MinSimilarity float64 `json:"min_similarity,omitempty" toml:"min_similarity" mapstructure:"min_similarity"`
	// EmbedderBin is the optional path to the local sherpa-onnx speaker embedding binary.
	EmbedderBin string `json:"embedder_bin,omitempty" toml:"embedder_bin" mapstructure:"embedder_bin"`
	// EmbedderModel is the optional path to the local ONNX speaker embedding model.
	EmbedderModel string `json:"embedder_model,omitempty" toml:"embedder_model" mapstructure:"embedder_model"`
}

// DefaultListenSpeakerMinSimilarity is the default cosine similarity floor for speaker match.
const DefaultListenSpeakerMinSimilarity = 0.72

// EffectiveUnknownAuthority resolves the authority for unrecognized speakers.
func (c ListenSpeakerConfig) EffectiveUnknownAuthority() string {
	switch strings.ToLower(strings.TrimSpace(c.UnknownAuthority)) {
	case "drop":
		return "drop"
	case "operator":
		return "operator"
	case "peer":
		return "peer"
	default:
		return "external"
	}
}

// EffectiveKnownAuthority resolves the default authority for matched/trained speakers.
func (c ListenSpeakerConfig) EffectiveKnownAuthority() string {
	switch strings.ToLower(strings.TrimSpace(c.KnownAuthority)) {
	case "external":
		return "external"
	case "peer":
		return "peer"
	default:
		return "operator"
	}
}

// EffectiveMinSimilarity resolves the speaker verification cosine similarity threshold.
func (c ListenSpeakerConfig) EffectiveMinSimilarity() float64 {
	if c.MinSimilarity > 0 && c.MinSimilarity <= 1.0 {
		return c.MinSimilarity
	}
	return DefaultListenSpeakerMinSimilarity
}

// ListenOmniConfig configures an optional full-duplex omni-modal sidecar
// (e.g. llama-omni-server running MiniCPM-o 5.5) for unified audio+vision+speech.
type ListenOmniConfig struct {
	// Enabled routes live listen/vision turns through the duplex omni sidecar.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// ServerURL is the base HTTP URL of llama-omni-server (default http://127.0.0.1:19095).
	ServerURL string `json:"server_url,omitempty" toml:"server_url,omitempty" mapstructure:"server_url"`
	// AutoStart launches and supervises llama-omni-server when Enabled is true.
	AutoStart bool `json:"auto_start" toml:"auto_start" mapstructure:"auto_start"`
	// BinaryPath is the path to the llama-omni-server executable.
	BinaryPath string `json:"binary_path,omitempty" toml:"binary_path,omitempty" mapstructure:"binary_path"`
	// ModelPath is the path to the MiniCPM-o GGUF (or LES 2.0 LCO-*.gguf) model file.
	ModelPath string `json:"model_path,omitempty" toml:"model_path,omitempty" mapstructure:"model_path"`
	// ContextSize sets -c for llama-omni-server (0 = default 16384).
	ContextSize int `json:"context_size,omitempty" toml:"context_size,omitempty" mapstructure:"context_size"`
	// GPULayers sets -ngl for llama-omni-server (0 = default 99).
	GPULayers int `json:"gpu_layers,omitempty" toml:"gpu_layers,omitempty" mapstructure:"gpu_layers"`
	// TTSGPULayers sets tts_gpu_layers passed to /v1/stream/omni_init (0 = default 100).
	TTSGPULayers int `json:"tts_gpu_layers,omitempty" toml:"tts_gpu_layers,omitempty" mapstructure:"tts_gpu_layers"`
	// UseTTS enables native omni speech synthesis (nil = true).
	UseTTS *bool `json:"use_tts,omitempty" toml:"use_tts,omitempty" mapstructure:"use_tts"`
	// DuplexMode enables native full-duplex time-division multiplexing (nil = true).
	DuplexMode *bool `json:"duplex_mode,omitempty" toml:"duplex_mode,omitempty" mapstructure:"duplex_mode"`
	// VisionBackend selects "metal" (default) or "coreml".
	VisionBackend string `json:"vision_backend,omitempty" toml:"vision_backend,omitempty" mapstructure:"vision_backend"`
	// Token2WavDevice selects the vocoder device (default "gpu:0").
	Token2WavDevice string `json:"token2wav_device,omitempty" toml:"token2wav_device,omitempty" mapstructure:"token2wav_device"`
	// ExtraArgs appends operator-supplied flags to llama-omni-server without code changes.
	ExtraArgs []string `json:"extra_args,omitempty" toml:"extra_args,omitempty" mapstructure:"extra_args"`
	// RequestTimeoutSeconds bounds HTTP calls to llama-omni-server (0 = default 60).
	RequestTimeoutSeconds int `json:"request_timeout_seconds,omitempty" toml:"request_timeout_seconds,omitempty" mapstructure:"request_timeout_seconds"`
}

// EffectiveServerURL returns the configured server URL or default loopback port 19095.
func (c ListenOmniConfig) EffectiveServerURL() string {
	if u := strings.TrimSpace(c.ServerURL); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://127.0.0.1:19095"
}

// EffectiveUseTTS reports whether native omni TTS is enabled (default true).
func (c ListenOmniConfig) EffectiveUseTTS() bool {
	if c.UseTTS == nil {
		return true
	}
	return *c.UseTTS
}

// EffectiveDuplexMode reports whether full-duplex mode is enabled (default true).
func (c ListenOmniConfig) EffectiveDuplexMode() bool {
	if c.DuplexMode == nil {
		return true
	}
	return *c.DuplexMode
}
