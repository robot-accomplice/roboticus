// Code organization: the ONE answer to "who is this sender", shared by every inbound path.
package daemon

import (
	"context"

	"roboticus/internal/api/routes"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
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
	// Live in-chat admission counts as allowlist membership. The adapters already treat an
	// operator's /admit as equivalent to a config entry (internal/channel/chat_admission.go
	// orders "explicit allowlist entry, then live admission, then deny-on-empty"), so a
	// config-only answer here would resolve a deliberately admitted sender to External and
	// silently make /admit grant delivery without recognition.
	if !senderInAllowlist && d.store != nil {
		repo := db.NewRBACRepository(d.store)
		for _, scope := range []string{chatID, senderID} {
			if scope == "" {
				continue
			}
			if ok, err := repo.IsChatAdmitted(ctx, platform, scope); err == nil && ok {
				allowlistConfigured, senderInAllowlist = true, true
				break
			}
		}
	}
	return routes.ClaimFacts{
		AllowlistConfigured:  allowlistConfigured,
		SenderInAllowlist:    senderInAllowlist,
		TrustedSenderIDs:     trustedIDs,
		OperatorSenderIDs:    operatorIDs,
		PreResolvedPrincipal: rbacPreResolvedPrincipal(ctx, d.store, platform, senderID),
	}
}

// scopeIsOperator says whether a session scope key ("telegram:<chat id>") resolves to operator
// authority under the same rules an inbound message from that chat gets: claimFacts and
// claimIsOperator. Memory curation uses it for user messages stored before message authority was
// recorded (docs/design/dreaming-durable-facts.md). A scope that is not a chat connector address
// (api:, a machine session) is not the operator's; email carries no sender authentication here, so
// the unauthenticated-sender cap keeps it below operator.
func (d *Daemon) scopeIsOperator(ctx context.Context, scopeKey string) bool {
	platform, id, ok := core.SplitQualifiedAddress(scopeKey)
	if !ok || id == "" {
		return false
	}
	return d.claimIsOperator(d.inboundClaim(ctx, channel.InboundMessage{Platform: platform, SenderID: id, ChatID: id}))
}

// ScopeResolver returns scopeIsOperator for a config and store outside a running daemon, so the
// measurement harness (scripts/factproto) judges older messages by the same rules as curation.
func ScopeResolver(cfg *core.Config, store *db.Store) func(scopeKey string) bool {
	d := &Daemon{cfg: cfg, store: store}
	return func(scopeKey string) bool { return d.scopeIsOperator(context.Background(), scopeKey) }
}
