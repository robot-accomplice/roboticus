package daemon

import (
	"context"

	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

// rbacPreResolvedAuthority is the daemon-side wiring of RBAC Phase 2: a (channel,
// sender) pair bound to a managed user pre-resolves the claim authority from its
// role, bypassing the config-based scalar path. It returns nil to fall back to that
// path.
//
// FAIL-SAFE by construction — RBAC can only ADD a resolution, never block a turn or
// escalate on error: a nil store, no binding for the pair, or any lookup error all
// return nil (the existing config-based authority runs unchanged). Authority is the
// single code-defined core.RoleToAuthority mapping (an unknown/absent role floors at
// External), bindings are operator-created + audited, and the consuming claim caps
// the ceiling at operator — so a stored role can never be silently promoted past
// what the pipeline gates on. With no bindings yet (the `roboticus user` CLI is the
// remaining Phase-2 piece) this is a no-op, so wiring it now is behavior-preserving.
func rbacPreResolvedAuthority(ctx context.Context, store db.Querier, channel, senderID string) *core.AuthorityLevel {
	if store == nil {
		return nil
	}
	res, err := db.NewRBACRepository(store).LookupPrincipal(ctx, channel, senderID)
	if err != nil {
		log.Warn().Err(err).Str("channel", channel).Str("sender", senderID).
			Msg("rbac principal lookup failed; using config-based authority")
		return nil
	}
	if res == nil {
		return nil
	}
	auth := res.Authority
	return &auth
}
