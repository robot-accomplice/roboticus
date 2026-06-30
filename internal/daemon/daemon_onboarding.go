package daemon

import (
	"context"
	"fmt"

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
	// An operator may not target THEMSELVES: a self-grant would pin operator authority
	// into the RBAC tables for a config-only operator, so later removing their
	// operator_sender_ids entry would NOT revoke them (the RBAC binding wins). /grant
	// confers a role on SOMEONE ELSE.
	if msg.SenderID == intent.TargetSender {
		return "Refused: you can't grant a role to yourself. Onboarding confers a role on another sender."
	}
	actor := msg.Platform + ":" + msg.SenderID
	if err := db.NewRBACRepository(d.store).GrantRoleAtomic(ctx, msg.Platform, intent.TargetSender, intent.Role, actor); err != nil {
		log.Error().Err(err).Str("platform", msg.Platform).Str("target", intent.TargetSender).
			Str("role", intent.Role).Msg("onboarding: atomic grant failed")
		return "Onboarding failed: could not record the grant. Nothing was changed."
	}
	log.Info().Str("platform", msg.Platform).Str("target", intent.TargetSender).
		Str("role", intent.Role).Str("by", actor).Msg("onboarding: role granted by operator")
	return fmt.Sprintf("Granted role %s to %s:%s.", intent.Role, msg.Platform, intent.TargetSender)
}
