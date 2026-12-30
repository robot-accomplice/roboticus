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
	return nil
}

// EffectiveAuthority resolves the configured microphone authority ("external" by default,
// or "operator" when explicitly opted in on a private desktop).
func (c ListenConfig) EffectiveAuthority() string {
	if strings.EqualFold(strings.TrimSpace(c.Authority), "operator") {
		return "operator"
	}
	return "external"
}
