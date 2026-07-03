package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
)

// handleInboundOnboarding authorizes and performs a parsed /grant command in the
// DAEMON layer — authority decisions and RBAC writes live here, not in the
// connector (which only parses). It resolves the invoker's effective authority
// from the OPERATOR's configured security policy (so an allowlist_authority=
// operator sender is recognized, not silently floored by the default config),
// HARD-gates on AuthorityOperator (a non-operator can't invoke /grant at all, and
// an operator can't target THEMSELVES), and records the grant atomically. Returns
// the operator-facing reply.
func (d *Daemon) handleInboundOnboarding(ctx context.Context, msg channel.InboundMessage, claim *pipeline.ChannelClaimContext, intent *channel.OnboardingIntent, usage string) string {
	if intent == nil {
		// The verb matched but the args were malformed / the role invalid; the
		// parser produced the explicit (never silent) refusal text.
		return usage
	}
	// Effective authority from the OPERATOR's configured security policy — NOT the
	// default config. An allowlisted operator must resolve as operator here.
	invokerAuthority := pipeline.ResolveSecurityClaim(
		pipeline.AuthorityChannel, claim, core.ClaimSecurityConfigFromConfig(d.cfg)).Authority
	if invokerAuthority != core.AuthorityOperator {
		// Rule 14: record the refused privilege-grant attempt — the audit table only
		// logs successful writes, so a boundary probe would otherwise leave no trail.
		log.Warn().Str("platform", msg.Platform).Str("sender", msg.SenderID).
			Str("requested_role", intent.Role).Str("target", intent.TargetSender).
			Msg("onboarding: /grant refused, invoker is not an operator")
		return "Refused: only an operator can grant a role. Authority is operator-granted, never self-claimed."
	}
	repo := db.NewRBACRepository(d.store)

	// Resolve the target to a concrete sender id. An @handle is resolved against the
	// passive username directory (populated from messages we've seen — Telegram's API
	// can't resolve an arbitrary @username), so an operator can onboard by the @handle
	// visible in a group chat. A bare token is treated as a raw sender id (backward
	// compatible). An @handle we've never seen is refused explicitly — we never grant
	// to a target we can't pin to an id.
	targetSender := intent.TargetSender
	if strings.HasPrefix(targetSender, "@") {
		resolved, err := repo.LookupSenderIDByUsername(ctx, msg.Platform, targetSender)
		if err != nil {
			log.Error().Err(err).Str("platform", msg.Platform).Str("handle", intent.TargetSender).
				Msg("onboarding: username directory lookup failed")
			return "Onboarding failed: could not resolve that @username. Nothing was changed."
		}
		if resolved == "" {
			return fmt.Sprintf("Refused: I haven't seen %s on %s yet, so I can't resolve their id. "+
				"Ask them to send a message here first, then retry — or grant by numeric sender id.",
				intent.TargetSender, msg.Platform)
		}
		targetSender = resolved
	}

	// An operator may not target THEMSELVES: a self-grant would pin operator authority
	// into the RBAC tables for a config-only operator, so later removing their
	// operator_sender_ids entry would NOT revoke them (the RBAC binding wins). /grant
	// confers a role on SOMEONE ELSE. Checked on the RESOLVED id so @self-handle is
	// caught too.
	if msg.SenderID == targetSender {
		return "Refused: you can't grant a role to yourself. Onboarding confers a role on another sender."
	}
	actor := msg.Platform + ":" + msg.SenderID
	if err := repo.GrantRoleAtomic(ctx, msg.Platform, targetSender, intent.Role, actor); err != nil {
		log.Error().Err(err).Str("platform", msg.Platform).Str("target", targetSender).
			Str("role", intent.Role).Msg("onboarding: atomic grant failed")
		return "Onboarding failed: could not record the grant. Nothing was changed."
	}

	// If the grant is a packaged preset, install its starting tool policy for that role —
	// but never clobber an operator's existing customization (mirrors `user grant-preset`).
	// The grant already committed; surface any policy problem to the operator (fail loud),
	// don't swallow it.
	policyNote := installPresetPolicy(ctx, repo, intent.Role, actor)

	log.Info().Str("platform", msg.Platform).Str("target", targetSender).
		Str("role", intent.Role).Str("by", actor).Msg("onboarding: role granted by operator")
	who := msg.Platform + ":" + targetSender
	if strings.HasPrefix(intent.TargetSender, "@") {
		who = intent.TargetSender + " (" + who + ")"
	}
	return fmt.Sprintf("Granted role %s to %s.%s", intent.Role, who, policyNote)
}

// installPresetPolicy installs the packaged tool policy for a preset grant, unless the
// role's policy was already customized (then it is left as-is). Returns an operator-
// facing suffix describing the outcome (empty for a non-preset role). The grant has
// already committed, so a policy failure is reported, never silent (no-silent-failures).
func installPresetPolicy(ctx context.Context, repo *db.RBACRepository, role, actor string) string {
	preset, ok := core.RolePresetByName(role)
	if !ok {
		return "" // base role (operator/peer/external): authority only, no tool policy.
	}
	existing, err := repo.GetRoleToolPolicy(ctx, preset.Name)
	if err != nil {
		log.Error().Err(err).Str("role", preset.Name).Msg("onboarding: read role tool policy failed")
		return " (warning: role granted, but I couldn't check its tool policy — set it with `roboticus user role-policy`)"
	}
	if existing != nil {
		return fmt.Sprintf(" (kept the existing %s tool policy)", preset.Name)
	}
	tp := preset.ToolPolicy()
	if err := repo.SetRoleToolPolicy(ctx, preset.Name, tp.Mode, tp.Tools, actor); err != nil {
		log.Error().Err(err).Str("role", preset.Name).Msg("onboarding: install preset tool policy failed")
		return " (warning: role granted, but its tool policy failed to install — set it with `roboticus user role-policy`)"
	}
	return fmt.Sprintf(" Tool policy: %s %v.", tp.Mode, tp.Tools)
}
