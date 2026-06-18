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
