// Code organization: part of package pipeline, split from config.go (~500-line cap).
package pipeline

import (
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/guards"
)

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
		GuardSet:               guards.GuardSetFull,
		AuthorityMode:          AuthorityAPIKey,
		BudgetTier:             1,    // L1: standard
		BotCommandDispatch:     true, // Interactive API/CLI/Dashboard/Streaming support /undo, /backups, /help, /status
		PostTurnIngest:         true,
		NicknameRefinement:     true,
		InjectDiagnostics:      true,
		ChannelLabel:           "api",
	}
}

// PresetA2APeer returns the pipeline preset for an authenticated peer Roboticus instance
// delegating a task over /api/a2a/v1/delegate. Authority is capped at the peer's
// configured authority_ceiling ("peer" default, opt-in "operator" for trusted hosts).
func PresetA2APeer(authority core.AuthorityLevel) Config {
	cfg := PresetAPI()
	cfg.ChannelLabel = "a2a"
	cfg.NicknameRefinement = false
	if authority >= core.AuthorityOperator {
		cfg.AuthorityMode = AuthorityControlSurface
	} else {
		cfg.AuthorityMode = AuthorityPeerSurface
	}
	return cfg
}

// PresetTest returns the dry-run preset for the HTTP API. It is PresetAPI with persona
// skills enabled, so an operator can prove a skill dispatches without a live channel.
// Every turn runs on the read-only tool surface, which fails closed: a tool that is not
// read-only exploration (including any unknown MCP tool) is blocked, so a test turn can
// never send, write, schedule, or spend.
func PresetTest() Config {
	cfg := PresetAPI()
	cfg.SkillFirstEnabled = true
	cfg.ReadOnlyToolSurface = true
	cfg.ChannelLabel = "test"
	return cfg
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
	// Benchmark turns must not persist episode mechanics, tool-output episodes,
	// or turn summaries into durable memory, or later runs recall earlier runs'
	// answers and contaminate benchmark scores (#235).
	cfg.PostTurnIngest = false
	return cfg
}

// PresetBenchmarkControlSurface is the benchmark preset for an exercise started from a control
// surface: the CLI (`roboticus models exercise`) or the dashboard's control channel. An exercise runs
// at the authority of the surface that starts it, like every other turn. The control surfaces
// act AS the operator, so they get Operator; the HTTP route keeps PresetBenchmark and the
// configured API authority. The CLI used to reach Operator only through the claim fallback that
// granted the API Operator, and the control channel ran at the API's Peer.
func PresetBenchmarkControlSurface() Config {
	cfg := PresetBenchmark()
	cfg.AuthorityMode = AuthorityControlSurface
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
		GuardSet:               guards.GuardSetStream,
		AuthorityMode:          AuthorityAPIKey,
		BudgetTier:             1,    // L1: standard
		BotCommandDispatch:     true, // Interactive API/CLI/Dashboard/Streaming support /undo, /backups, /help, /status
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
		GuardSet:               guards.GuardSetFull,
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
	// Spoken voice turns do not use slash-command skill-first dispatch; disabling it
	// also omits the ## Active Skills inventory block (~1.2 KB) from listen prompts.
	cfg.SkillFirstEnabled = false
	return cfg
}

// PresetListenWithAuthority returns the listen preset with an explicit operator-configured
// authority override. Default ("external" or empty) stays pinned to AuthorityAmbient;
// "operator" opts in to AuthorityControlSurface on a private single-user desktop so
// spoken requests may invoke tools.
func PresetListenWithAuthority(platform, authority string) Config {
	cfg := PresetListen(platform)
	switch strings.ToLower(strings.TrimSpace(authority)) {
	case "operator":
		cfg.AuthorityMode = AuthorityControlSurface
	case "peer":
		cfg.AuthorityMode = AuthorityPeerSurface
	}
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
		GuardSet:               guards.GuardSetFull,
		AuthorityMode:          AuthoritySelfGen,
		BudgetTier:             0,    // L0: minimal (cron tasks are self-contained)
		BudgetTierIsCeiling:    true, // ...and L0 is a LIMIT here, not a target: see BudgetTierIsCeiling
		PostTurnIngest:         true,
		NicknameRefinement:     false,
		InjectDiagnostics:      false,
		ChannelLabel:           "cron",
		CronDelegationWrap:     true,
	}
}
