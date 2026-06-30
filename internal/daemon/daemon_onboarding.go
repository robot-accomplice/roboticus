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
// HARD-gates on AuthorityOperator (no self-claim), and records the grant
// atomically. Returns the operator-facing reply.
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
		return "Refused: only an operator can grant a role. Authority is operator-granted, never self-claimed."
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
