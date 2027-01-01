package pipeline

import (
	"roboticus/internal/core"
	"roboticus/internal/pipeline/guards"
)

// InferenceMode controls whether the pipeline uses the ReAct loop or SSE streaming.
type InferenceMode int

const (
	InferenceStandard  InferenceMode = iota // Full ReAct loop with tool use
	InferenceStreaming                      // SSE streaming, no ReAct
)

// SessionResolutionMode controls how sessions are resolved.
type SessionResolutionMode int

const (
	SessionFromBody    SessionResolutionMode = iota // Client provides session_id in request
	SessionFromChannel                              // Derived from (platform, chat_id)
	SessionDedicated                                // One-off session (cron jobs)
)

// AuthorityMode determines how RBAC authority is resolved.
type AuthorityMode int

const (
	AuthorityAPIKey  AuthorityMode = iota // Resolved from API key claims
	AuthorityChannel                      // Resolved from channel sender context
	AuthoritySelfGen                      // Self-generated (cron, internal)
	// AuthorityControlSurface is a first-party local operator control surface: the
	// CLI, the TUI, and the dashboard's loopback-gated websocket control channel.
	// These exist to act AS the operator (it is why the dashboard/TUI/CLI use the
	// websocket control channel rather than the peer-authority HTTP API), so they
	// resolve to operator authority. Remote HTTP API callers keep AuthorityAPIKey.
	AuthorityControlSurface
	// AuthorityAmbient is an unauthenticated ambient capture surface: the always-on
	// microphone. Any audible speaker (the operator, a bystander, a TV, a smart
	// speaker) can utter the wake phrase, and there is no per-speaker identity or
	// secret to authenticate against, so it ALWAYS resolves to the least authority
	// (External) regardless of any attached claim. This is a deliberate trust-boundary
	// decision, not an accident of an identity-less channel lookup: an ambient
	// wake-phrase command can never wield operator or peer capability.
	AuthorityAmbient
	// AuthorityPeerSurface pins a surface to Peer authority (read-only tools allowed,
	// outbound channel sends and operator-only actions blocked). Used when [listen]
	// authority or speaker verification resolves a microphone turn to "peer".
	AuthorityPeerSurface
)

// Config declares which pipeline stages are active. Every boolean flag
// corresponds to a stage that is either fully on or fully off — no branching
// within stages. This is the core of the connector-factory pattern: connectors
// select a preset, the pipeline executes uniformly.
type Config struct {
	// Input defense.
	InjectionDefense bool // L1/L2 injection detection and sanitization
	DedupTracking    bool // Track in-flight duplicates, reject concurrent identical requests

	// Session.
	SessionResolution SessionResolutionMode

	// Pre-inference.
	DecompositionGate      bool // Evaluate decomposition for multi-agent delegation
	DelegatedExecution     bool // Execute orchestrate-subagents tool before LLM
	SpecialistControls     bool // Handle specialist creation control flows
	ShortcutsEnabled       bool // Try execution shortcuts before LLM
	SkillFirstEnabled      bool // Match input against skill triggers
	ShortFollowupExpansion bool // Expand short reactions by prepending prior context

	// ReadOnlyToolSurface forces every turn of this preset onto the read-only tool surface,
	// whatever the caller's Input says. A preset that exists to exercise the agent without
	// side effects owns that guarantee here, so no route has to remember to set it.
	ReadOnlyToolSurface bool

	// Inference.
	InferenceMode InferenceMode
	GuardSet      guards.GuardSetPreset // Guard set for fresh inference

	// Authority.
	AuthorityMode AuthorityMode

	// Post-inference.
	PostTurnIngest     bool // Background memory ingestion after turn
	NicknameRefinement bool // Background LLM-driven session naming

	// Context budget tier (L0-L3). Higher tiers allow more history + memory.
	// Matches Rust's ContextBudgetConfig tiers.
	BudgetTier int // 0=L0 (minimal), 1=L1 (standard), 2=L2 (extended), 3=L3 (maximum)

	// BudgetTokens are per-tier token budgets from core config. If zero, defaults apply.
	BudgetTokens [4]int // [L0, L1, L2, L3] — from ContextBudgetConfig

	// BudgetTierIsCeiling reinterprets BudgetTier for this turn as a hard CEILING on the context
	// budget rather than a target for it.
	//
	// The two readings are genuinely different and both are wanted. Normally the budget follows the
	// serving model's context window, because pinning a 128k model to a fixed tier starves history,
	// memory and evidence on every turn. That is right for a conversation, whose useful context
	// grows, and wrong for a deterministic scheduled task, whose context should not: handing a cron
	// run a 49k budget because the model happens to hold one only invites it to fill it, and a turn
	// made entirely of tool steps will.
	//
	// Opt-in per preset, so raising it is a deliberate act by whoever declares the turn kind rather
	// than a side effect of which model answered. The ceiling itself is still the operator's number
	// (BudgetTokens / ContextBudgetConfig), not a constant introduced here.
	BudgetTierIsCeiling bool

	// Model routing overrides.
	ModelOverride    string // Force a specific model, bypassing router
	PreferLocalModel bool   // Prefer local models over cloud when quality is comparable
	NoEscalate       bool   // Disable LLM fallback/escalation for benchmark-style calls

	// Task/planner controls.
	TaskOperatingState      string // Operator-injected task context (e.g., "maintenance")
	BackgroundBudget        int    // Token budget for background/low-priority turns
	CronDelegationWrap      bool   // Wrap cron-triggered turns in delegation context
	BotCommandDispatch      bool   // Dispatch bot commands to tool executor directly
	SessionNicknameOverride string // Override auto-generated session nickname

	// Output.
	InjectDiagnostics bool   // Inject diagnostics metadata into system prompt
	ChannelLabel      string // Human-readable label for logging/cost tracking
}

// ChannelClaimContext carries channel-specific authority data for ChannelClaim resolution.
type ChannelClaimContext struct {
	SenderID            string
	ChatID              string
	Platform            string
	SenderInAllowlist   bool
	AllowlistConfigured bool
	TrustedSenderIDs    []string
	// OperatorSenderIDs are the configured operator identity's sender/chat IDs
	// (security.operator_sender_ids). A match grants the operator (owner) the top
	// human authority via ClaimSourceOperatorIdentity.
	OperatorSenderIDs []string
	// PreResolvedPrincipal, when non-nil, is the RBAC principal already resolved
	// upstream (the daemon's RBAC identity-binding lookup). When set,
	// ResolveSecurityClaim builds the claim directly from its role-derived
	// Authority AND carries the principal onto the claim so the per-role tool
	// policy can enforce; it bypasses config-based resolution. It is nil when the
	// sender has no RBAC binding, so config-based resolution runs unchanged.
	PreResolvedPrincipal *core.PrincipalResolution
	// SenderAuth is the sender-authentication result for the message, nil when none ran.
	SenderAuth *core.SenderAuthResult
}

// ResolveSecurityClaim resolves a full SecurityClaim using the core resolvers.
// The claim carries source tracking for audit and ceiling enforcement, not just a level.
// ResolveBudget returns the token budget for the configured tier.
// Uses BudgetTokens from core config if set, else falls back to defaults.
func (c Config) ResolveBudget() int {
	tier := c.BudgetTier
	if tier < 0 || tier > 3 {
		tier = 1
	}
	if c.BudgetTokens[tier] > 0 {
		return c.BudgetTokens[tier]
	}
	return core.DefaultContextBudgetTiers()[tier]
}

// ResolveSecurityClaim resolves the session's security claim. EVERY return from the
// resolution below passes through core.CapUnauthenticatedSenderChannel, so a channel
// whose sender identity nothing authenticated cannot reach owner authority by ANY path.
//
// The wrapper is the point. The first attempt at this cap lived inside
// core.ResolveChannelClaim, which the RBAC pre-resolved-principal fast path returns
// before ever reaching -- so the cap was real, tested, documented, and bypassed. There
// are eight returns in the function below; capping them one at a time is how that
// happens again.
func ResolveSecurityClaim(mode AuthorityMode, claim *ChannelClaimContext, sec core.ClaimSecurityConfig) core.SecurityClaim {
	return core.CapUnauthenticatedSenderChannel(resolveSecurityClaimUncapped(mode, claim, sec))
}

// SurfaceAuthority is the authority a turn on a surface resolves to when it carries no
// per-sender claim: what the HTTP API (AuthorityAPIKey) or a local control surface
// (AuthorityControlSurface) is worth. A writer that acts for a surface outside a turn, such as
// a cron job created over REST or the dashboard, records this, so the stored authority is the
// one that surface's own turns get and cannot drift from it.
func SurfaceAuthority(mode AuthorityMode, sec core.ClaimSecurityConfig) core.AuthorityLevel {
	return ResolveSecurityClaim(mode, nil, sec).Authority
}

// resolveSecurityClaimUncapped is the resolution itself. Call ResolveSecurityClaim, not
// this: its result has not been capped.
func resolveSecurityClaimUncapped(mode AuthorityMode, claim *ChannelClaimContext, sec core.ClaimSecurityConfig) core.SecurityClaim {
	if mode == AuthorityAmbient {
		// Unauthenticated ambient microphone (see AuthorityAmbient). Pin the least authority
		// AND a ceiling that can never rise, independent of any claim, so an ambient wake-phrase
		// command is bounded to what an anonymous external caller can do and can never escalate
		// no matter who is speaking or what is said. This is resolved BEFORE the RBAC fast path
		// below on purpose: that path ignores the mode and returns Ceiling=Operator whenever a
		// pre-resolved principal is attached, which would silently lift the ambient ceiling and
		// let a mic turn carrying an RBAC principal escalate to operator capability.
		return core.SecurityClaim{
			Authority: core.AuthorityExternal,
			Sources:   []core.ClaimSource{core.ClaimSourceAnonymous},
			Ceiling:   core.AuthorityExternal,
			Channel:   core.ChannelListen,
		}
	}
	if mode == AuthorityPeerSurface {
		return core.SecurityClaim{
			Authority: core.AuthorityPeer,
			Sources:   []core.ClaimSource{core.ClaimSourceAnonymous},
			Ceiling:   core.AuthorityPeer,
			Channel:   core.ChannelListen,
		}
	}
	// Pre-resolved authority (Phase 2: RBAC principal lookup) bypasses config-based
	// GRANT resolution — the RBAC role authority is authoritative and wins over config
	// grants. The threat-caution ceiling is NOT applied here, and does not need to be:
	// Pipeline.stageAuthority applies applyThreatCautionCeiling to the resolved authority
	// path-agnostically (config AND this RBAC fast-path alike) when the turn is flagged
	// caution, so a hijacked RBAC operator turn is still capped to the ceiling. That is
	// the single enforcement point for the caution downgrade; duplicating it here would
	// be a second, dead mechanism (the input claim never carries the caution signal —
	// stageAuthority sources it from injection detection). PreResolvedPrincipal is LIVE:
	// the daemon wires rbacPreResolvedPrincipal for every inbound message, so this branch
	// runs whenever the sender has an RBAC binding (nil = no binding -> config path below).
	if claim != nil && claim.PreResolvedPrincipal != nil {
		principal := claim.PreResolvedPrincipal
		authority := principal.Authority
		sources := []core.ClaimSource{core.ClaimSourceRBAC}
		// UNIFY the two operator-identity sources: the configured operator (the owner,
		// security.operator_sender_ids) is an un-downgradable FLOOR. RBAC may RAISE
		// authority for others, but a low-role RBAC binding must never silently downgrade
		// the owner below Operator and lock them out of their own agent. This only ever
		// raises the OWNER to their config-granted level — it cannot escalate a non-owner
		// — and threat caution still caps it downstream (stageAuthority), so it is not a
		// caution bypass.
		if core.MatchesOperatorIdentity(claim.Platform, claim.SenderID, claim.ChatID, claim.OperatorSenderIDs) && sec.OperatorAuthority > authority {
			authority = sec.OperatorAuthority
			sources = append(sources, core.ClaimSourceOperatorIdentity)
		}
		// Carry the resolved principal onto the claim so the per-role tool policy rule
		// (internal/agent/policy) can enforce the bound role's tool allow/deny list. Without
		// this, PrincipalResolution is nil on the live path and the rule always no-ops — the
		// policy would be a finished-but-inert mechanism. The owner-floor above only raises
		// AUTHORITY; the role (and thus its tool policy) is unchanged, so an operator who has
		// deliberately bound themselves a restrictive role still gets that role's tool policy.
		return core.SecurityClaim{
			Authority:           authority,
			Sources:             sources,
			Ceiling:             core.AuthorityOperator,
			SenderID:            claim.SenderID,
			Channel:             claim.Platform,
			PrincipalResolution: principal,
			SenderAuth:          claim.SenderAuth,
		}
	}
	switch mode {
	case AuthorityAPIKey:
		return core.ResolveAPIClaim(false, core.ChannelAPI, sec)
	case AuthoritySelfGen:
		return core.SecurityClaim{
			Authority: core.AuthoritySelfGenerated,
			Sources:   []core.ClaimSource{},
			Ceiling:   core.AuthorityOperator,
			SenderID:  "cron",
			Channel:   core.ChannelCron,
		}
	case AuthorityControlSurface:
		// First-party local operator control surface (CLI / TUI / dashboard websocket,
		// all loopback-gated). The operator is the only principal who can reach these,
		// so the turn resolves to operator authority — the remote HTTP API keeps the
		// peer-level AuthorityAPIKey path.
		return core.SecurityClaim{
			Authority: core.AuthorityOperator,
			Sources:   []core.ClaimSource{core.ClaimSourceOperatorIdentity},
			Ceiling:   core.AuthorityOperator,
			SenderID:  "operator",
			Channel:   core.ChannelControl,
		}
	case AuthorityChannel:
		if claim == nil {
			return core.SecurityClaim{
				Authority: core.AuthorityExternal,
				Sources:   []core.ClaimSource{core.ClaimSourceAnonymous},
				Ceiling:   core.AuthorityOperator,
				Channel:   core.ChannelUnknown,
			}
		}
		return core.ResolveChannelClaim(&core.ChannelClaimContext{
			SenderID:            claim.SenderID,
			ChatID:              claim.ChatID,
			Channel:             claim.Platform,
			SenderInAllowlist:   claim.SenderInAllowlist,
			AllowlistConfigured: claim.AllowlistConfigured,
			TrustedSenderIDs:    claim.TrustedSenderIDs,
			OperatorSenderIDs:   claim.OperatorSenderIDs,
			SenderAuth:          claim.SenderAuth,
		}, sec)
	}
	return core.SecurityClaim{
		Authority: core.AuthorityExternal,
		Sources:   []core.ClaimSource{core.ClaimSourceAnonymous},
		Ceiling:   core.AuthorityOperator,
	}
}
