package core

// SecurityClaim is the immutable security principal resolved from all authentication
// layers. Constructed by claim resolvers (ResolveChannelClaim, ResolveAPIClaim,
// ResolveA2AClaim) — callers receive it but cannot modify the authority decision.
//
// This is the Go port of Rust's kopos-core SecurityClaim. The composition
// algorithm is: effective = min(max(grants...), min(ceilings...)).
// Positive grants OR across layers (any layer can grant authority).
// Negative ceilings AND across layers (strictest restriction wins).
type SecurityClaim struct {
	// Authority is the resolved effective authority after claim composition.
	Authority AuthorityLevel `json:"authority"`
	// Sources identifies which authentication layer(s) contributed positive grants.
	Sources []ClaimSource `json:"sources"`
	// Ceiling is the effective ceiling applied by negative restrictions.
	Ceiling AuthorityLevel `json:"ceiling"`
	// ThreatDowngraded is true if the threat scanner applied a binding downgrade.
	ThreatDowngraded bool `json:"threat_downgraded"`
	// SenderID is the original sender identifier for audit trail.
	SenderID string `json:"sender_id"`
	// Channel is the channel that produced this claim.
	Channel string `json:"channel"`
	// PrincipalResolution carries the RBAC principal this claim was resolved
	// from, when resolution went through the RBAC tables. It is nil on the
	// config-based resolution path (the only path wired in Phase 1), so its
	// presence is purely additive and changes no current behavior.
	PrincipalResolution *PrincipalResolution `json:"principal_resolution,omitempty"`
}

// ClaimSource identifies which authentication layer contributed a positive grant.
type ClaimSource int

const (
	// ClaimSourceChannelAllowList means the sender passed the channel's allow-list.
	ClaimSourceChannelAllowList ClaimSource = iota
	// ClaimSourceTrustedSenderID means the sender matched channels.trusted_sender_ids.
	ClaimSourceTrustedSenderID
	// ClaimSourceAPIKey means HTTP API key authentication.
	ClaimSourceAPIKey
	// ClaimSourceWSTicket means WebSocket ticket authentication.
	ClaimSourceWSTicket
	// ClaimSourceA2ASession means A2A ECDH session key agreement.
	ClaimSourceA2ASession
	// ClaimSourceAnonymous means no authentication source — anonymous/default.
	ClaimSourceAnonymous
	// ClaimSourceOperatorIdentity means the sender matched the configured
	// operator identity (security.operator_sender_ids) — the agent's own
	// operator/owner. Granted Operator authority, distinct from the manual
	// trusted_sender_ids escape hatch and from the allowlist (peers stay Peer).
	ClaimSourceOperatorIdentity
	// ClaimSourceRBAC means authority was resolved from an RBAC identity binding's
	// role (the daemon-side principal lookup), not the config-scalar path. Recording
	// it — rather than mislabeling the turn as allow-list — makes the audit trail name
	// the real authority source for an RBAC-resolved turn.
	ClaimSourceRBAC
)

func (c ClaimSource) String() string {
	switch c {
	case ClaimSourceChannelAllowList:
		return "channel_allow_list"
	case ClaimSourceTrustedSenderID:
		return "trusted_sender_id"
	case ClaimSourceAPIKey:
		return "api_key"
	case ClaimSourceWSTicket:
		return "ws_ticket"
	case ClaimSourceA2ASession:
		return "a2a_session"
	case ClaimSourceAnonymous:
		return "anonymous"
	case ClaimSourceOperatorIdentity:
		return "operator_identity"
	case ClaimSourceRBAC:
		return "rbac_binding"
	default:
		return "unknown"
	}
}

// ChannelClaimContext carries the inputs that a channel adapter knows about
// the sender, used by ResolveChannelClaim to derive a SecurityClaim.
type ChannelClaimContext struct {
	SenderID            string
	ChatID              string
	Channel             string
	SenderInAllowlist   bool
	AllowlistConfigured bool
	ThreatIsCaution     bool
	TrustedSenderIDs    []string
	// OperatorSenderIDs are the configured operator identity's sender/chat IDs
	// (security.operator_sender_ids, captured at onboarding). A match grants
	// Operator authority via ClaimSourceOperatorIdentity — the operator's own
	// channel is recognized as the owner without manual trusted_sender_ids wiring.
	OperatorSenderIDs []string
}

// ClaimSecurityConfig holds the configurable authority levels used by claim
// resolution. These are typically sourced from the SecurityConfig in config.go.
type ClaimSecurityConfig struct {
	AllowlistAuthority   AuthorityLevel
	TrustedAuthority     AuthorityLevel
	APIAuthority         AuthorityLevel
	ThreatCautionCeiling AuthorityLevel
	// OperatorAuthority is granted when a sender matches the configured operator
	// identity. The operator == the owner, so this is Operator by default.
	OperatorAuthority AuthorityLevel
}

// DefaultClaimSecurityConfig returns the default claim security configuration.
// Allowlist grants Peer, trusted grants Operator, API grants Operator, threat
// ceiling downgrades to External.
func DefaultClaimSecurityConfig() ClaimSecurityConfig {
	return ClaimSecurityConfig{
		AllowlistAuthority:   AuthorityPeer,
		TrustedAuthority:     AuthorityOperator,
		APIAuthority:         AuthorityOperator,
		ThreatCautionCeiling: AuthorityExternal,
		OperatorAuthority:    AuthorityOperator,
	}
}

// ClaimSecurityConfigFromConfig builds the runtime ClaimSecurityConfig that the
// claim resolvers consume from the operator's SecurityConfig strings
// (security.allowlist_authority / trusted_authority / api_authority). It starts
// from DefaultClaimSecurityConfig() and overrides each authority level only when
// the corresponding config string is set and parses to a known authority name;
// an empty or (validation having already rejected unknown values) absent field
// keeps today's hardcoded default, so behavior is preserved when unconfigured.
//
// This is the wiring that makes the three config knobs actually govern runtime
// authority instead of being stored-but-inert. The threat-caution ceiling and
// the operator-identity authority are not exposed as their own config strings
// here and retain their defaults.
func ClaimSecurityConfigFromConfig(cfg *Config) ClaimSecurityConfig {
	sec := DefaultClaimSecurityConfig()
	if cfg == nil {
		return sec
	}
	if level, ok := ParseAuthorityLevel(cfg.Security.AllowlistAuthority); ok {
		sec.AllowlistAuthority = level
	}
	if level, ok := ParseAuthorityLevel(cfg.Security.TrustedAuthority); ok {
		sec.TrustedAuthority = level
	}
	if level, ok := ParseAuthorityLevel(cfg.Security.APIAuthority); ok {
		sec.APIAuthority = level
	}
	// The injection-caution ceiling is an operator-owned knob (security.threat_caution_ceiling):
	// it caps authority once injection is suspected. It was surfaced (validated, healed, dashboard-
	// rendered) but never read here, so the configured value had zero runtime effect and the ceiling
	// was always the hardcoded External default -- a wired-but-inert seam. Read it like the others;
	// validation already bounds it to {External, Peer, SelfGenerated} so it can never be raised to
	// Operator (a hijacked operator turn is still capped below Operator).
	if level, ok := ParseAuthorityLevel(cfg.Security.ThreatCautionCeiling); ok {
		sec.ThreatCautionCeiling = level
	}
	return sec
}

// MatchesOperatorIdentity reports whether a sender matches the configured operator
// identity (security.operator_sender_ids) — the agent's own owner, captured at
// onboarding. A match is by sender id OR chat id (either identifies the owner's
// channel). It is the single check shared by the config claim path
// (ResolveChannelClaim) and the RBAC fast-path owner-floor, so the two operator-
// identity sources are reconciled through one definition.
func MatchesOperatorIdentity(senderID, chatID string, operatorSenderIDs []string) bool {
	for _, id := range operatorSenderIDs {
		if id != "" && (id == senderID || id == chatID) {
			return true
		}
	}
	return false
}

// UnauthenticatedSenderCeiling is the highest authority a channel may reach while its
// sender identity is unverified, caller-supplied text rather than an authenticated
// account. Peer, deliberately: the sender can still be recognised by an explicit
// allowlist, but cannot reach the authority that clears RiskForbidden at the tool sink.
const UnauthenticatedSenderCeiling = AuthorityPeer

// ChannelSenderIdentityIsUnauthenticated reports whether a channel's sender identity
// arrives as text the sender chose, rather than an account the transport authenticated.
//
// Email is the case this exists for. The SMTP `From:` header is unauthenticated, and
// nothing in this process checks it: internal/channel/dkim.go's verifier has NO
// production caller, so DKIM is dead code (and dkim.go:122 admits its canonicalization
// would be wrong even if wired). Without that check, granting Operator on a `From:`
// match makes an attacker-chosen header the owner's credential.
//
// This is a ceiling rather than a removed grant on purpose: the grant layers stay
// intact and legible, and the cap states WHY the authority cannot be honoured, so
// wiring real sender authentication later is one condition here rather than a rewrite.
func ChannelSenderIdentityIsUnauthenticated(channel string) bool {
	return channel == channelEmail
}

// channelEmail mirrors mail.PlatformEmail. core cannot import internal/mail, so
// TestUnauthenticatedSenderCeilingCoversTheEmailPlatform pins the two together.
const channelEmail = "email"

// ResolveChannelClaim resolves a SecurityClaim for a channel-originated message.
// This is the single authority resolution path for Telegram, Discord, WhatsApp,
// Signal, and Email messages.
func ResolveChannelClaim(ctx *ChannelClaimContext, sec ClaimSecurityConfig) SecurityClaim {
	var grants []AuthorityLevel
	var sources []ClaimSource
	var ceilings []AuthorityLevel

	// Positive grants (OR — any layer can grant)

	// Layer 1: Channel allow-list
	if ctx.AllowlistConfigured && ctx.SenderInAllowlist {
		grants = append(grants, sec.AllowlistAuthority)
		sources = append(sources, ClaimSourceChannelAllowList)
	}

	// Layer 2: trusted_sender_ids
	if len(ctx.TrustedSenderIDs) > 0 {
		for _, id := range ctx.TrustedSenderIDs {
			if id == ctx.ChatID || id == ctx.SenderID {
				grants = append(grants, sec.TrustedAuthority)
				sources = append(sources, ClaimSourceTrustedSenderID)
				break
			}
		}
	}

	// Layer 3: operator identity — the agent's own operator/owner, captured at
	// onboarding. A match grants Operator (OR-composed), so the operator's own
	// channel is recognized without manual trusted_sender_ids wiring. A
	// non-operator allowlisted peer is unaffected and stays Peer.
	if MatchesOperatorIdentity(ctx.SenderID, ctx.ChatID, ctx.OperatorSenderIDs) {
		grants = append(grants, sec.OperatorAuthority)
		sources = append(sources, ClaimSourceOperatorIdentity)
	}

	// Negative ceilings (AND — strictest restriction wins)
	if ctx.ThreatIsCaution {
		ceilings = append(ceilings, sec.ThreatCautionCeiling)
	}

	// A channel whose sender identity nothing authenticated cannot confer owner
	// authority, however many layers above granted it. See
	// ChannelSenderIdentityIsUnauthenticated.
	if ChannelSenderIdentityIsUnauthenticated(ctx.Channel) {
		ceilings = append(ceilings, UnauthenticatedSenderCeiling)
	}

	return composeClaim(grants, sources, ceilings, ctx.SenderID, ctx.Channel)
}

// ResolveAPIClaim resolves a SecurityClaim for an HTTP API or WebSocket request.
func ResolveAPIClaim(threatIsCaution bool, channel string, sec ClaimSecurityConfig) SecurityClaim {
	grants := []AuthorityLevel{sec.APIAuthority}
	sources := []ClaimSource{ClaimSourceAPIKey}
	var ceilings []AuthorityLevel

	if threatIsCaution {
		ceilings = append(ceilings, sec.ThreatCautionCeiling)
	}

	return composeClaim(grants, sources, ceilings, "api", channel)
}

// ResolveA2AClaim resolves a SecurityClaim for an A2A (agent-to-agent) session.
// A2A peers receive Peer authority — never Operator.
func ResolveA2AClaim(threatIsCaution bool, senderID string, sec ClaimSecurityConfig) SecurityClaim {
	grants := []AuthorityLevel{AuthorityPeer}
	sources := []ClaimSource{ClaimSourceA2ASession}
	var ceilings []AuthorityLevel

	if threatIsCaution {
		ceilings = append(ceilings, sec.ThreatCautionCeiling)
	}

	return composeClaim(grants, sources, ceilings, senderID, "a2a")
}

// composeClaim applies the claim composition algorithm:
// effective = min(max(grants...), min(ceilings...))
func composeClaim(
	grants []AuthorityLevel,
	sources []ClaimSource,
	ceilings []AuthorityLevel,
	senderID, channel string,
) SecurityClaim {
	// Best grant (OR — any layer can grant)
	effectiveGrant := AuthorityExternal
	if len(grants) == 0 {
		sources = append(sources, ClaimSourceAnonymous)
	} else {
		effectiveGrant = maxAuthority(grants...)
	}

	// Strictest ceiling (AND — all must allow)
	effectiveCeiling := AuthorityOperator // no restrictions by default
	if len(ceilings) > 0 {
		effectiveCeiling = minAuthority(ceilings...)
	}

	finalAuthority := minAuthority(effectiveGrant, effectiveCeiling)
	threatDowngraded := len(ceilings) > 0 && finalAuthority < effectiveGrant

	return SecurityClaim{
		Authority:        finalAuthority,
		Sources:          sources,
		Ceiling:          effectiveCeiling,
		ThreatDowngraded: threatDowngraded,
		SenderID:         senderID,
		Channel:          channel,
	}
}

// maxAuthority returns the highest AuthorityLevel from the given values.
// Uses the iota ordering: External(0) < Peer(1) < SelfGenerated(2) < Operator(3).
func maxAuthority(levels ...AuthorityLevel) AuthorityLevel {
	best := levels[0]
	for _, l := range levels[1:] {
		if l > best {
			best = l
		}
	}
	return best
}

// minAuthority returns the lowest AuthorityLevel from the given values.
func minAuthority(levels ...AuthorityLevel) AuthorityLevel {
	worst := levels[0]
	for _, l := range levels[1:] {
		if l < worst {
			worst = l
		}
	}
	return worst
}
