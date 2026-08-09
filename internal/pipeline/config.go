package pipeline

import "roboticus/internal/core"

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

// GuardSetPreset selects which guard chain to apply.
type GuardSetPreset int

const (
	GuardSetFull   GuardSetPreset = iota // All guards (10)
	GuardSetStream                       // Reduced set for SSE (6)
	GuardSetNone                         // No guards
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
	// AuthorityUnauthenticatedAPI is an HTTP API turn admitted WITHOUT a key, by the
	// loopback fallback that applies when no api_key is configured (the default). The
	// caller proved nothing about who it is: any local process -- a package postinstall
	// script, a browser extension's native host, a compromised shell -- can produce such
	// a request. AuthorityAPIKey grants api_authority ("operator" by default) on the
	// assumption a key was presented, which on this path is false, so the same request
	// that is refused permission to STOP the browser would otherwise reach bash, config_set
	// and wallet spend with no key, no approval, and no human in the loop.
	//
	// Resolved like AuthorityAmbient, and for the same reason: an unauthenticated surface
	// is pinned to the least authority with a ceiling it cannot raise. Presenting a
	// configured api_key keeps AuthorityAPIKey and the configured authority.
	AuthorityUnauthenticatedAPI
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

	// Inference.
	InferenceMode InferenceMode
	GuardSet      GuardSetPreset // Guard set for fresh inference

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

// PresetAPI returns the standard API preset (full pipeline, standard inference).
// PresetAPI returns the standard HTTP API preset (full pipeline, operator authority).
//
// Stage rationale for non-default values:
//
//	SpecialistControls: false  — API clients manage their own specialist UX
//	SkillFirstEnabled:  false  — skill-first routing only for interactive channels
//	NicknameRefinement: true   — web sessions display nicknames
//	InjectDiagnostics:  true   — API clients benefit from diagnostic hints
func PresetAPI() Config {
	return Config{
		InjectionDefense:       true,
		DedupTracking:          true,
		SessionResolution:      SessionFromBody,
		DecompositionGate:      true,
		DelegatedExecution:     true,
		SpecialistControls:     false,
		ShortcutsEnabled:       true,
		SkillFirstEnabled:      false,
		ShortFollowupExpansion: true,
		InferenceMode:          InferenceStandard,
		GuardSet:               GuardSetFull,
		AuthorityMode:          AuthorityAPIKey,
		BudgetTier:             1, // L1: standard
		PostTurnIngest:         true,
		NicknameRefinement:     true,
		InjectDiagnostics:      true,
		ChannelLabel:           "api",
	}
}

// PresetBenchmark returns the in-process benchmark preset. It intentionally
// mirrors the standard API pipeline behavior, but carries a distinct connector
// label so exercise/warm-up traces are not misclassified as external API
// traffic.
func PresetBenchmark() Config {
	cfg := PresetAPI()
	cfg.ChannelLabel = "benchmark"
	// Benchmark turns DELIBERATELY repeat the same prompt across models, iterations,
	// and (with parallel exercise) concurrently — that is the measurement, not a
	// double-submission. In-flight dedup would reject concurrent same-prompt turns
	// from different models as "duplicate request" (surfaced by parallel exercise),
	// so it must be off here.
	cfg.DedupTracking = false
	return cfg
}

// PresetCLI returns the in-process CLI/manual-operation preset. It mirrors the
// standard pipeline path without implying an HTTP API loopback.
func PresetCLI() Config {
	cfg := PresetAPI()
	cfg.ChannelLabel = "cli"
	cfg.AuthorityMode = AuthorityControlSurface
	return cfg
}

// PresetTUI returns the in-process terminal UI preset. It intentionally mirrors
// the CLI path but preserves the invoking surface in traces and logs.
func PresetTUI() Config {
	cfg := PresetCLI()
	cfg.ChannelLabel = "tui"
	return cfg
}

// PresetVoice returns the in-process voice command preset. STT/TTS policy lives
// outside the pipeline, but the agent turn still needs voice-specific telemetry.
func PresetVoice() Config {
	cfg := PresetCLI()
	cfg.ChannelLabel = "voice"
	return cfg
}

// PresetDashboard returns the first-party Web UI preset. It uses the same
// canonical pipeline as other interactive entry points without labeling the
// turn as an external HTTP API invocation.
func PresetDashboard() Config {
	cfg := PresetAPI()
	cfg.ChannelLabel = "dashboard"
	cfg.AuthorityMode = AuthorityControlSurface
	return cfg
}

// PresetStreaming returns the SSE streaming preset (reduced guards, no nickname).
//
// Stage rationale for non-default values:
//
//	GuardSet:           GuardSetStream (6 guards) — retry-capable guards excluded from streaming
//	NicknameRefinement: false  — can't update session nickname mid-stream
//	SkillFirstEnabled:  false  — skill-first routing only for interactive channels
//	SpecialistControls: false  — API clients manage their own specialist UX
func PresetStreaming() Config {
	return Config{
		InjectionDefense:       true,
		DedupTracking:          true,
		SessionResolution:      SessionFromBody,
		DecompositionGate:      true,
		DelegatedExecution:     true,
		SpecialistControls:     false,
		ShortcutsEnabled:       true,
		SkillFirstEnabled:      false,
		ShortFollowupExpansion: true,
		InferenceMode:          InferenceStreaming,
		GuardSet:               GuardSetStream,
		AuthorityMode:          AuthorityAPIKey,
		BudgetTier:             1, // L1: standard
		PostTurnIngest:         true,
		NicknameRefinement:     false,
		InjectDiagnostics:      true,
		ChannelLabel:           "streaming",
	}
}

// PresetChannel returns the channel adapter preset (full pipeline, channel auth).
//
// Stage rationale for non-default values:
//
//	SpecialistControls: true   — channels have interactive specialist creation UX
//	SkillFirstEnabled:  true   — trigger-based skills on channel interactions
//	NicknameRefinement: false  — channels don't show session nicknames
//	InjectDiagnostics:  false  — diagnostic hints are API-specific
func PresetChannel(platform string) Config {
	return Config{
		InjectionDefense:       true,
		DedupTracking:          true,
		SessionResolution:      SessionFromChannel,
		DecompositionGate:      true,
		DelegatedExecution:     true,
		SpecialistControls:     true,
		ShortcutsEnabled:       true,
		SkillFirstEnabled:      true,
		ShortFollowupExpansion: true,
		InferenceMode:          InferenceStandard,
		GuardSet:               GuardSetFull,
		AuthorityMode:          AuthorityChannel,
		BudgetTier:             1,    // L1: channel minimum
		BotCommandDispatch:     true, // Channels support /help, /status, /tools, /whoami
		PostTurnIngest:         true,
		NicknameRefinement:     false,
		InjectDiagnostics:      false,
		ChannelLabel:           platform,
	}
}

// PresetListen returns the always-on microphone preset. It mirrors the channel
// pipeline (full guards, injection defense, channel session resolution) because a
// mic turn is an external channel message in every other respect, but it resolves
// authority through AuthorityAmbient: the listen surface is unauthenticated and
// ambient, so the turn is pinned to the least authority and can never escalate to
// operator or peer, no matter what the transcript says or who is speaking. Making
// the posture explicit here is the point: it must not depend on the accident of an
// identity-less channel claim resolving to External.
func PresetListen(platform string) Config {
	cfg := PresetChannel(platform)
	cfg.AuthorityMode = AuthorityAmbient
	return cfg
}

// PresetUnauthenticatedAPI returns the API preset for a request admitted WITHOUT a key,
// by the loopback fallback that applies when no api_key is configured. Identical to
// PresetAPI in every stage; only the authority resolution differs (see
// AuthorityUnauthenticatedAPI). The caller is a local process that proved no identity, so
// it runs the same pipeline an authenticated caller does and is bounded to what an
// anonymous external caller may do.
func PresetUnauthenticatedAPI() Config {
	cfg := PresetAPI()
	cfg.AuthorityMode = AuthorityUnauthenticatedAPI
	return cfg
}

// PresetCron returns the scheduled task preset (self-generated authority, minimal).
//
// Stage rationale for non-default values:
//
//	DedupTracking:      false  — scheduler guarantees uniqueness
//	DelegatedExecution: false  — cron tasks are self-contained
//	SpecialistControls: false  — no interactive specialist creation UX
//	ShortcutsEnabled:   false  — cron tasks are machine-generated; ack shortcuts don't apply
//	SkillFirstEnabled:  false  — cron tasks are self-contained
//	NicknameRefinement: false  — cron sessions are ephemeral
//	InjectDiagnostics:  false  — no user to see diagnostics
//	CronDelegationWrap: true   — prepend subagent delegation context
func PresetCron() Config {
	return Config{
		InjectionDefense:       true,
		DedupTracking:          false,
		SessionResolution:      SessionDedicated,
		DecompositionGate:      true,
		DelegatedExecution:     false,
		SpecialistControls:     false,
		ShortcutsEnabled:       false, // Cron tasks are machine-generated; ack shortcuts don't apply (Rust parity)
		SkillFirstEnabled:      false,
		ShortFollowupExpansion: false,
		InferenceMode:          InferenceStandard,
		GuardSet:               GuardSetFull,
		AuthorityMode:          AuthoritySelfGen,
		BudgetTier:             0, // L0: minimal (cron tasks are self-contained)
		PostTurnIngest:         true,
		NicknameRefinement:     false,
		InjectDiagnostics:      false,
		ChannelLabel:           "cron",
		CronDelegationWrap:     true,
	}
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
}

// ResolveSecurityClaim resolves a full SecurityClaim using the core resolvers.
// This replaces the former ResolveAuthority which only returned an AuthorityLevel.
// The full claim carries source tracking for audit and ceiling enforcement.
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
	// Fallback defaults (match core/config_defaults.go).
	defaults := [4]int{8000, 8000, 16000, 32000}
	return defaults[tier]
}

func ResolveSecurityClaim(mode AuthorityMode, claim *ChannelClaimContext, sec core.ClaimSecurityConfig) core.SecurityClaim {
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
			Channel:   "listen",
		}
	}
	if mode == AuthorityUnauthenticatedAPI {
		// Keyless loopback API caller (see AuthorityUnauthenticatedAPI). Same treatment as
		// the ambient microphone, resolved BEFORE the RBAC fast path for the same reason:
		// that path returns Ceiling=Operator whenever a principal is attached, which would
		// let an unauthenticated local process escalate by carrying an RBAC binding.
		//
		// The SOURCE matters as much as the level. The authenticated path stamps
		// ClaimSourceAPIKey unconditionally, so on this branch that label was a lie in the
		// audit trail: it recorded a key that was never presented. Anonymous is what
		// actually happened.
		return core.SecurityClaim{
			Authority: core.AuthorityExternal,
			Sources:   []core.ClaimSource{core.ClaimSourceAnonymous},
			Ceiling:   core.AuthorityExternal,
			Channel:   "api",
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
		if core.MatchesOperatorIdentity(claim.SenderID, claim.ChatID, claim.OperatorSenderIDs) && sec.OperatorAuthority > authority {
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
		}
	}
	switch mode {
	case AuthorityAPIKey:
		return core.ResolveAPIClaim(false, "api", sec)
	case AuthoritySelfGen:
		return core.SecurityClaim{
			Authority: core.AuthoritySelfGenerated,
			Sources:   []core.ClaimSource{},
			Ceiling:   core.AuthorityOperator,
			SenderID:  "cron",
			Channel:   "cron",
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
			Channel:   "control",
		}
	case AuthorityChannel:
		if claim == nil {
			return core.SecurityClaim{
				Authority: core.AuthorityExternal,
				Sources:   []core.ClaimSource{core.ClaimSourceAnonymous},
				Ceiling:   core.AuthorityOperator,
				Channel:   "unknown",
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
		}, sec)
	}
	return core.SecurityClaim{
		Authority: core.AuthorityExternal,
		Sources:   []core.ClaimSource{core.ClaimSourceAnonymous},
		Ceiling:   core.AuthorityOperator,
	}
}

// ResolveAuthority maps AuthorityMode to an AuthorityLevel.
// Convenience wrapper over ResolveSecurityClaim for callers that only need the
// level. It uses the default claim security config; production turns resolve
// through the pipeline with the config-derived levels (see stageAuthority).
func ResolveAuthority(mode AuthorityMode, claim *ChannelClaimContext) core.AuthorityLevel {
	return ResolveSecurityClaim(mode, claim, core.DefaultClaimSecurityConfig()).Authority
}
