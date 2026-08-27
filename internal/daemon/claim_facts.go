// Code organization: the ONE answer to "who is this sender", shared by every inbound path.
package daemon

import (
	"context"

	"kopos/internal/api/routes"
)

// claimFacts answers the authority facts for one sender: allowlist membership, the trusted/operator
// id lists, and the RBAC principal. Only the daemon can -- it holds the config and the store.
//
// It is a single method on purpose. Three paths need this answer and each used to get it differently:
//
//   - daemon_handlers.go (long-poll) built it correctly and inline;
//   - the webhook routes HARDCODED `SenderInAllowlist: true` and never set PreResolvedPrincipal --
//     granting allowlist authority with no allowlist check, and leaving the per-role tool policy inert
//     (F-SEC-1);
//   - the approval reconciler passed no claim at all, resuming operator-approved work as anonymous
//     (F-SEC-2).
//
// Three constructions, two of them wrong, and the wrong ones were the ones nobody looked at. That is
// the argument for one function rather than three careful call sites: a second claim builder is not a
// shortcut, it is a divergence waiting to happen.
//
// Fails CLOSED on missing state (no daemon, no store): not allowlisted, no principal. A caller that
// cannot learn the facts must not invent them.
func (d *Daemon) claimFacts(ctx context.Context, platform, senderID, chatID string) routes.ClaimFacts {
	if d == nil {
		return routes.ClaimFacts{}
	}
	var trustedIDs, operatorIDs []string
	if d.cfg != nil {
		if d.cfg.Security.TrustedSenderIDs != nil {
			trustedIDs = d.cfg.Security.TrustedSenderIDs
		}
		if d.cfg.Security.OperatorSenderIDs != nil {
			operatorIDs = d.cfg.Security.OperatorSenderIDs
		}
	}
	allowlistConfigured, senderInAllowlist := d.cfg.ChannelAllowlist(platform, senderID, chatID)
	return routes.ClaimFacts{
		AllowlistConfigured:  allowlistConfigured,
		SenderInAllowlist:    senderInAllowlist,
		TrustedSenderIDs:     trustedIDs,
		OperatorSenderIDs:    operatorIDs,
		PreResolvedPrincipal: rbacPreResolvedPrincipal(ctx, d.store, platform, senderID),
	}
}
