package teaming

import (
	"crypto/subtle"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"roboticus/internal/core"
)

// ResolvePeerToken expands an "env:VAR" token reference or returns the trimmed literal.
func ResolvePeerToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "env:") {
		return strings.TrimSpace(os.Getenv(strings.TrimSpace(strings.TrimPrefix(trimmed, "env:"))))
	}
	return trimmed
}

// AuthenticatePeer matches a bearer token (constant-time) and optional X-Roboticus-Peer handle
// against configured A2A peers. A peer with an empty resolved token never authenticates.
// If X-Roboticus-Peer carries the sender's agent name (e.g. "Duncan") while the receiver's
// [[a2a.peers]] alias is a host name (e.g. "mac"), an exact handle+token match is preferred
// first, and a unique constant-time bearer token match still authenticates cleanly.
func AuthenticatePeer(peers []core.A2APeerConfig, bearerToken, peerHandleHeader string) (core.A2APeerConfig, bool) {
	token := strings.TrimSpace(bearerToken)
	if token == "" {
		return core.A2APeerConfig{}, false
	}
	wantHandle := strings.ToLower(strings.TrimSpace(peerHandleHeader))
	var tokenMatch *core.A2APeerConfig
	for i := range peers {
		p := peers[i]
		expected := ResolvePeerToken(p.Token)
		if expected == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
			continue
		}
		if wantHandle == "" || strings.ToLower(strings.TrimSpace(p.Name)) == wantHandle {
			return p, true
		}
		if tokenMatch == nil {
			matched := p
			tokenMatch = &matched
		}
	}
	if tokenMatch != nil {
		return *tokenMatch, true
	}
	return core.A2APeerConfig{}, false
}

// FindPeer looks up a configured peer by case-insensitive name.
func FindPeer(peers []core.A2APeerConfig, name string) (core.A2APeerConfig, bool) {
	target := strings.ToLower(strings.TrimSpace(name))
	if target == "" {
		return core.A2APeerConfig{}, false
	}
	for _, p := range peers {
		if strings.ToLower(strings.TrimSpace(p.Name)) == target {
			return p, true
		}
	}
	return core.A2APeerConfig{}, false
}

// EffectiveCapabilities returns the normalized capability list for peer.
func EffectiveCapabilities(peer core.A2APeerConfig) []string {
	if len(peer.Capabilities) == 0 {
		return slices.Clone(AllCapabilities)
	}
	out := make([]string, 0, len(peer.Capabilities))
	for _, c := range peer.Capabilities {
		if norm := strings.ToLower(strings.TrimSpace(c)); norm != "" {
			out = append(out, norm)
		}
	}
	return out
}

// PeerAllowsCapability reports whether peer is authorized to invoke capability.
func PeerAllowsCapability(peer core.A2APeerConfig, capability string) bool {
	want := strings.ToLower(strings.TrimSpace(capability))
	for _, c := range EffectiveCapabilities(peer) {
		if c == want || c == "*" {
			return true
		}
	}
	return false
}

// EffectivePeerAuthority returns the authority ceiling granted to incoming requests from peer.
// Defaults to AuthorityPeer; opt-in "operator" grants AuthorityOperator.
func EffectivePeerAuthority(peer core.A2APeerConfig) core.AuthorityLevel {
	if strings.EqualFold(strings.TrimSpace(peer.AuthorityCeiling), "operator") {
		return core.AuthorityOperator
	}
	return core.AuthorityPeer
}

// EffectivePeerAuthorityName returns "operator" or "peer".
func EffectivePeerAuthorityName(peer core.A2APeerConfig) string {
	if EffectivePeerAuthority(peer) >= core.AuthorityOperator {
		return "operator"
	}
	return "peer"
}

// SanitizeArtifactRelPath cleans relPath and rejects absolute paths or ".." traversal.
func SanitizeArtifactRelPath(relPath string) (string, bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	if trimmed == "" || strings.HasPrefix(trimmed, "/") {
		return "", false
	}
	cleaned := filepath.ToSlash(filepath.Clean(trimmed))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", false
	}
	return cleaned, true
}

// SanitizePeerDirName turns a peer handle into a safe single directory segment.
func SanitizePeerDirName(handle string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(handle)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "peer"
	}
	return b.String()
}
