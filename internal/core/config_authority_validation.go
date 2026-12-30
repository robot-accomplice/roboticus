package core

import (
	"fmt"
	"strings"
)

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
