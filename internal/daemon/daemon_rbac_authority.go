package daemon

import (
	"context"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

// rbacPreResolvedPrincipal is the daemon-side wiring of RBAC Phase 2: a (channel,
// sender) pair bound to a managed user pre-resolves the full principal (role +
// role-derived authority) from its identity binding, bypassing the config-based
// scalar path. It returns nil to fall back to that path. The whole principal (not
// just its authority) is threaded through so the consuming claim can populate
// SecurityClaim.PrincipalResolution and the per-role tool policy can enforce.
//
// FAIL-SAFE by construction — RBAC can only ADD a resolution, never block a turn or
// escalate on error: a nil store, no binding for the pair, or any lookup error all
// return nil (the existing config-based authority runs unchanged). Authority is the
// single code-defined core.RoleToAuthority mapping (an unknown/absent role floors at
// External), bindings are operator-created + audited, and the consuming claim caps
// the ceiling at operator — so a stored role can never be silently promoted past
// what the pipeline gates on.
func rbacPreResolvedPrincipal(ctx context.Context, store *db.Store, channel, senderID string) *core.PrincipalResolution {
	if store == nil {
		return nil
	}
	res, err := db.NewRBACRepository(store).LookupPrincipal(ctx, channel, senderID)
	if err != nil {
		log.Warn().Err(err).Str("channel", channel).Str("sender", senderID).
			Msg("rbac principal lookup failed; using config-based authority")
		return nil
	}
	return res
}

// recordInboundUsername passively records the sender's @handle -> id in the RBAC
// username directory so an operator can later onboard by @handle. The handle comes
// from the connector's inbound metadata ("sender_username"); it is absent for senders
// with no public @username (Telegram allows that), in which case this is a no-op and
// onboarding falls back to the numeric sender id. Best-effort: a nil store, a missing
// handle, or a write error never blocks or fails the turn (the directory is telemetry,
// not authority state).
func (d *Daemon) recordInboundUsername(ctx context.Context, msg channel.InboundMessage) {
	if d.store == nil || msg.SenderID == "" || msg.Metadata == nil {
		return
	}
	username, _ := msg.Metadata["sender_username"].(string)
	if username == "" {
		return
	}
	if err := db.NewRBACRepository(d.store).RecordChannelUsername(ctx, msg.Platform, username, msg.SenderID); err != nil {
		log.Debug().Err(err).Str("platform", msg.Platform).Str("sender", msg.SenderID).
			Msg("rbac: record inbound username failed (directory write; non-fatal)")
	}
}
