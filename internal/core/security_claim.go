package core

import "strings"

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
	// ThreatDowngraded is true if the INJECTION-CAUTION ceiling bound this claim --
	// i.e. the threat scanner actually fired. It gates durable-memory ingestion
	// (pipeline.turnUnsafeToIngest), so anything else that borrows this flag silently
	// destroys memory and writes an audit trail pointing at a detector that never ran.
	ThreatDowngraded bool `json:"threat_downgraded"`
	// SenderUnauthenticated is true if the claim was capped because the channel's
	// sender identity is unverified (see CapUnauthenticatedSenderChannel). It is a
	// property of the sender's authentication, not a threat signal: it is true on every email
	// turn whose sender did not pass (see ChannelSenderIdentityIsUnauthenticated), including
	// entirely benign ones, and must never gate memory or be reported as injection caution.
	SenderUnauthenticated bool `json:"sender_unauthenticated,omitempty"`
	// SenderAuth is the recorded sender-authentication result the cap consulted. Nil when no check
	// ran. It is never serialized: its Header holds sender-influenced bytes.
	SenderAuth *SenderAuthResult `json:"-"`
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
	// SenderAuth is the sender-authentication result for this message, nil when none ran.
	SenderAuth *SenderAuthResult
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

// DefaultClaimSecurityConfig returns the default claim security configuration. The three
// configurable grants come from the shipped config defaults (defaultSecurityConfig), so an unset
// field resolves to exactly what a fresh install ships with. They used to be a second, hand-kept
// copy here, and when the API default was lowered to Peer this copy kept Operator: an empty
// api_authority, or a nil config, still granted the API Operator. The threat ceiling downgrades
// to External; the operator identity grants Operator.
func DefaultClaimSecurityConfig() ClaimSecurityConfig {
	shipped := defaultSecurityConfig()
	return ClaimSecurityConfig{
		AllowlistAuthority:   mustParseShippedAuthority(shipped.AllowlistAuthority),
		TrustedAuthority:     mustParseShippedAuthority(shipped.TrustedAuthority),
		APIAuthority:         mustParseShippedAuthority(shipped.APIAuthority),
		ThreatCautionCeiling: AuthorityExternal,
		OperatorAuthority:    AuthorityOperator,
	}
}

// mustParseShippedAuthority parses a compiled-in default. A default that does not parse is a
// build defect, not an operator input, so it panics rather than falling back to some level.
func mustParseShippedAuthority(name string) AuthorityLevel {
	level, ok := ParseAuthorityLevel(name)
	if !ok {
		panic("core: shipped authority default " + name + " does not parse")
	}
	return level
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
//
// AN ENTRY MAY BE QUALIFIED OR BARE, and the two mean different things.
//
//   - A QUALIFIED entry, "telegram:8086033392", matches on that platform only. It is a
//     full address, so it also tells the daemon where to send a notice.
//   - A BARE entry, "8086033392", matches the id on ANY platform. It is not an address:
//     no channel adapter exposes a membership test, so nothing can work out which
//     platform owns it. Every config written before qualified entries existed is bare,
//     and keeps working exactly as before.
//
// The platform argument is the channel the claim arrives on. An empty platform matches
// bare entries only: a qualified entry names a platform, so it cannot match a sender
// whose platform is unknown.
func MatchesOperatorIdentity(platform, senderID, chatID string, operatorSenderIDs []string) bool {
	platform = strings.ToLower(strings.TrimSpace(platform))
	for _, entry := range operatorSenderIDs {
		if entry == "" {
			continue
		}
		id := entry
		if p, qid, ok := SplitQualifiedAddress(entry); ok {
			if p != platform {
				continue
			}
			id = qid
		}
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
// Email is the case this exists for. The SMTP `From:` header is text the sender chose.
// Without a check, granting Operator on a `From:` match makes an attacker-chosen header
// the owner's credential.
//
// An email sender is treated as authenticated ONLY when both hold:
//  1. claim.SenderAuth says the provider reported DMARC pass with alignment for the sender's
//     domain, and the full verdict (which also needs a local DKIM pass) is Authenticated.
//  2. The sender matches a bound identity: an allowlist entry, a trusted or operator sender
//     id, or an RBAC binding, as resolved by the daemon's claimFacts.
//
// Anything else keeps the Peer ceiling, including a nil SenderAuth and an empty
// channels.email.authserv_id.
//
// This is a ceiling rather than a removed grant on purpose: the grant layers stay
// intact and legible, and the cap states WHY the authority cannot be honoured.
func ChannelSenderIdentityIsUnauthenticated(claim SecurityClaim) bool {
	if claim.Channel != channelEmail {
		return false
	}
	return !claim.SenderAuth.DMARCAligned() || !claim.SenderAuth.Authenticated || !senderIdentityIsBound(claim)
}

// senderIdentityIsBound reports whether the claim resolved the sender to a configured identity.
func senderIdentityIsBound(claim SecurityClaim) bool {
	if claim.PrincipalResolution != nil {
		return true
	}
	for _, s := range claim.Sources {
		switch s {
		case ClaimSourceChannelAllowList, ClaimSourceTrustedSenderID, ClaimSourceOperatorIdentity, ClaimSourceRBAC:
			return true
		}
	}
	return false
}

// channelEmail mirrors mail.PlatformEmail. core cannot import internal/mail, so
// TestUnauthenticatedSenderCeilingCoversTheEmailPlatform pins the two together.
const channelEmail = "email"

// CapUnauthenticatedSenderChannel enforces UnauthenticatedSenderCeiling on a claim that
// has ALREADY been resolved, whatever resolved it. It lifts the ceiling only through
// ChannelSenderIdentityIsUnauthenticated, i.e. on a real sender-authentication pass for a
// bound identity.
//
// It exists because the ceiling inside ResolveChannelClaim was not enough. That function
// has exactly one production caller, inside one arm of pipeline.ResolveSecurityClaim's
// mode switch, and that switch is skipped entirely when an RBAC principal is
// pre-resolved -- which the daemon wires for EVERY inbound message. So an email sender
// with any RBAC binding bypassed the ceiling and reached Operator, the level that clears
// RiskForbidden at the tool sink. The guard was at the author's site, not at the class:
// the same mistake this ceiling was written to fix.
//
// Applied to a resolved claim, this cannot be bypassed by adding another resolution
// path, because a new path still has to produce a SecurityClaim. Both Authority and
// Ceiling are capped: leaving Ceiling at Operator would let a later stage raise the
// authority back up.
func CapUnauthenticatedSenderChannel(claim SecurityClaim) SecurityClaim {
	if !ChannelSenderIdentityIsUnauthenticated(claim) {
		return claim
	}
	if claim.Authority > UnauthenticatedSenderCeiling {
		claim.Authority = UnauthenticatedSenderCeiling
	}
	if claim.Ceiling > UnauthenticatedSenderCeiling {
		claim.Ceiling = UnauthenticatedSenderCeiling
	}
	claim.SenderUnauthenticated = true
	return claim
}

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
	if MatchesOperatorIdentity(ctx.Channel, ctx.SenderID, ctx.ChatID, ctx.OperatorSenderIDs) {
		grants = append(grants, sec.OperatorAuthority)
		sources = append(sources, ClaimSourceOperatorIdentity)
	}

	// Negative ceilings (AND — strictest restriction wins)
	if ctx.ThreatIsCaution {
		ceilings = append(ceilings, sec.ThreatCautionCeiling)
	}

	// The unauthenticated-sender cap is applied by CapUnauthenticatedSenderChannel, NOT
	// as a ceiling here. Two reasons. It must record its own reason field rather than be
	// indistinguishable from an injection-caution downgrade, and it must be the SAME
	// mechanism the pipeline applies to every other resolution path -- a second copy
	// here is how the two would drift.
	claim := composeClaim(grants, sources, ceilings, ctx.ThreatIsCaution, ctx.SenderID, ctx.Channel)
	claim.SenderAuth = ctx.SenderAuth
	return CapUnauthenticatedSenderChannel(claim)
}

// ResolveAPIClaim resolves a SecurityClaim for an HTTP API or WebSocket request.
func ResolveAPIClaim(threatIsCaution bool, channel string, sec ClaimSecurityConfig) SecurityClaim {
	grants := []AuthorityLevel{sec.APIAuthority}
	sources := []ClaimSource{ClaimSourceAPIKey}
	var ceilings []AuthorityLevel

	if threatIsCaution {
		ceilings = append(ceilings, sec.ThreatCautionCeiling)
	}

	return composeClaim(grants, sources, ceilings, threatIsCaution, "api", channel)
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

	return composeClaim(grants, sources, ceilings, threatIsCaution, senderID, "a2a")
}

// composeClaim applies the claim composition algorithm:
// effective = min(max(grants...), min(ceilings...))
func composeClaim(
	grants []AuthorityLevel,
	sources []ClaimSource,
	ceilings []AuthorityLevel,
	threatIsCaution bool,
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
	// ONLY the injection-caution ceiling sets this. It used to be `len(ceilings) > 0`,
	// which meant any new ceiling -- such as the unauthenticated-sender cap -- silently
	// became "the threat scanner fired", and every benign operator email turn was
	// excluded from durable memory for a detector that never ran.
	threatDowngraded := threatIsCaution && finalAuthority < effectiveGrant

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
