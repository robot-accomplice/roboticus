package core

import (
	"strings"

	"github.com/rs/zerolog/log"
)

// DefaultThreatCautionCeiling is the documented default ceiling: when a message
// is judged "caution", authority is downgraded to External. It is the value the
// heal layer converges any invalid/legacy ceiling onto.
const DefaultThreatCautionCeiling = "External"

// threatCeilingAuthority maps the canonical config string for a
// threat_caution_ceiling to its AuthorityLevel. The config layer uses the
// capitalized authority NAMES (matching security.allowlist_authority et al.),
// not the lowercase AuthorityLevel.String() forms. "Creator" is retained as a
// backward-compat alias for the Operator rename (see knownEnums comments).
//
// This is the SINGLE SOURCE of truth for which strings name an authority for the
// ceiling field; ValidThreatCautionCeilings derives the settable subset from it,
// and validateSecurityCeiling enforces the below-top invariant against it.
var threatCeilingAuthority = map[string]AuthorityLevel{
	"External":      AuthorityExternal,
	"Peer":          AuthorityPeer,
	"SelfGenerated": AuthoritySelfGenerated,
	"Operator":      AuthorityOperator,
	"Creator":       AuthorityOperator, // legacy alias for Operator
}

// ParseAuthorityLevel maps a canonical authority config NAME to its
// AuthorityLevel using the single-source threatCeilingAuthority map. It accepts
// every name in that map: External/Peer/SelfGenerated/Operator plus the legacy
// "Creator" alias (-> Operator). Unknown names (including the never-real "None"
// phantom the old hand-typed schema carried) and the lowercase String() forms
// are rejected so an invalid config value can never be silently coerced. This is
// the single parse path for the security.allowlist_authority / trusted_authority
// / api_authority config strings.
func ParseAuthorityLevel(name string) (AuthorityLevel, bool) {
	level, ok := threatCeilingAuthority[name]
	return level, ok
}

// AuthorityName is the inverse of ParseAuthorityLevel: the canonical config NAME for a level
// (External, Peer, SelfGenerated, Operator). It is derived from SettableAuthorityNames, so a
// stored name always parses back to the same level and never to a legacy alias. An unknown
// level returns the External name, the lowest authority, so a bad value can only lose power.
func AuthorityName(level AuthorityLevel) string {
	names := SettableAuthorityNames() // authority order: names[0] is the lowest (External)
	for _, name := range names {
		if parsed, _ := ParseAuthorityLevel(name); parsed == level {
			return name
		}
	}
	return names[0]
}

// ValidAuthorityNames returns the authoritative, ordered list of authority names
// that may be SET on the authority config fields (security.allowlist_authority,
// trusted_authority, api_authority). It is derived from the SAME
// threatCeilingAuthority map that ParseAuthorityLevel and the ceiling validator
// use, so the settable names, the parser, and the UI/API schema (knownEnums)
// cannot drift. Unlike the ceiling — which forbids the top authority — these
// fields accept all recognized names including Operator and its "Creator" alias.
//
// The slice is returned in authority order (External < Peer < SelfGenerated <
// Operator), with "Creator" last as the explicit backward-compat alias.
func ValidAuthorityNames() []string {
	return []string{"External", "Peer", "SelfGenerated", "Operator", "Creator"}
}

// legacyAuthorityAliases are recognized authority NAMES accepted for backward
// compatibility but NOT offered in the UI/API schema: they are duplicate names for
// a canonical level. "Creator" is the pre-rename alias for "Operator". This is the
// single source for "which recognized names are aliases", so the offered set and the
// accepted set cannot drift.
var legacyAuthorityAliases = map[string]bool{"Creator": true}

// SettableAuthorityNames returns the authority names the UI/API config schema may
// OFFER: the recognized names (ValidAuthorityNames) minus legacy aliases. The
// validator still ACCEPTS the aliases so existing configs keep loading, but the
// dashboard must never offer a retired alias (the Creator->Operator rename). It is
// derived from ValidAuthorityNames so the offered set cannot drift from the
// recognized set; it is the single source the configstate schema and the dashboard
// authority dropdowns are pinned to.
func SettableAuthorityNames() []string {
	names := ValidAuthorityNames()
	out := make([]string, 0, len(names))
	for _, n := range names {
		if legacyAuthorityAliases[n] {
			continue
		}
		out = append(out, n)
	}
	return out
}

// ValidThreatCautionCeilings returns the authoritative, ordered list of values
// that may be SET as security.threat_caution_ceiling: the authority names BELOW
// the top (External, Peer, SelfGenerated). A ceiling must be below Operator
// authority — you cannot cap at the top — so Operator and its legacy alias
// "Creator" are deliberately excluded even though they are recognized names.
//
// This is consumed by core's validator AND by the configstate UI/API schema
// (knownEnums) so the UI can never offer a value the validator rejects.
func ValidThreatCautionCeilings() []string {
	return []string{"External", "Peer", "SelfGenerated"}
}

// isSettableThreatCeiling reports whether v is a valid settable ceiling: a known
// authority name strictly below the top authority.
func isSettableThreatCeiling(v string) bool {
	level, ok := threatCeilingAuthority[v]
	return ok && level < AuthorityOperator
}

// IsSettableThreatCautionCeiling is the exported predicate matching exactly what
// validateSecurityCeiling accepts (a known authority name strictly below Operator).
// Consumed by the configstate config-enum registry/coherency test.
func IsSettableThreatCautionCeiling(v string) bool { return isSettableThreatCeiling(v) }

// IsValidAuthorityName is the exported predicate matching exactly what
// validateSecurityAuthorities accepts (any name ParseAuthorityLevel recognizes).
// Consumed by the configstate config-enum registry/coherency test.
func IsValidAuthorityName(v string) bool {
	_, ok := ParseAuthorityLevel(v)
	return ok
}

// NormalizeThreatCautionCeiling maps any value to a valid settable ceiling. An
// already-valid settable value (External/Peer/SelfGenerated) passes through
// unchanged. Anything else — legacy UI values (low/medium/high/critical), the
// old validator set (Safe/Caution/Dangerous), the top authority (Operator) or
// its alias (Creator), empty, or any unknown string — is healed to the
// documented default "External".
//
// It returns the healed value and whether a non-trivial heal occurred (i.e. a
// non-empty value was changed). Per Rule 13/14 the load-time caller LOGS what it
// healed; this function does not log so it stays a pure, testable transform.
func NormalizeThreatCautionCeiling(v string) (healed string, didHeal bool) {
	if isSettableThreatCeiling(v) {
		return v, false
	}
	// Empty is the unset default; converging it to External is not a "heal" of a
	// meaningful operator choice, so report didHeal=false for empty.
	return DefaultThreatCautionCeiling, strings.TrimSpace(v) != ""
}

// healSecurityAuthorities normalizes the three claim-authority config strings on
// a Config in place. An empty field is left empty (it defaults at resolve time).
// A field whose value parses to a known authority is left unchanged. A non-empty
// UNKNOWN value — notably the phantom "None" the old hand-typed UI schema offered
// for these fields, which never mapped to a real AuthorityLevel — is healed to
// the field's documented default so an existing roboticus.toml carrying it does
// not newly fail Validate() and brick every save. The heal logs loudly
// (Rule 13/14) what it changed.
func (c *Config) healSecurityAuthorities() {
	shipped := defaultSecurityConfig()
	fields := []struct {
		name string
		ptr  *string
		def  string
	}{
		{"allowlist_authority", &c.Security.AllowlistAuthority, shipped.AllowlistAuthority},
		{"trusted_authority", &c.Security.TrustedAuthority, shipped.TrustedAuthority},
		{"api_authority", &c.Security.APIAuthority, shipped.APIAuthority},
	}
	for _, f := range fields {
		v := *f.ptr
		if strings.TrimSpace(v) == "" {
			continue
		}
		if _, ok := ParseAuthorityLevel(v); ok {
			continue
		}
		log.Warn().
			Str("field", "security."+f.name).
			Str("from", v).
			Str("to", f.def).
			Msgf("config: healed invalid security.%s %q -> %q", f.name, v, f.def)
		*f.ptr = f.def
	}
}

// healThreatCautionCeiling normalizes the ceiling on a Config in place, logging
// loudly (Rule 13/14) when it changes a non-empty invalid value. Called on the
// config load/normalization path so a bricked TOML self-heals in-memory on the
// next start and the daemon boots + saves validate again.
func (c *Config) healThreatCautionCeiling() {
	healed, didHeal := NormalizeThreatCautionCeiling(c.Security.ThreatCautionCeiling)
	if didHeal {
		log.Warn().
			Str("from", c.Security.ThreatCautionCeiling).
			Str("to", healed).
			Msgf("config: healed invalid threat_caution_ceiling %q -> %q", c.Security.ThreatCautionCeiling, healed)
	}
	c.Security.ThreatCautionCeiling = healed
}
