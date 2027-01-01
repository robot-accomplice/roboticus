package daemon

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/operator"
	"roboticus/internal/securityaudit"
)

// maybeNoticeOperatorIdentity emits a startup warning when external messaging channels
// are enabled with no security.operator_sender_ids configured (KOP-393), or a one-time
// nudge when session history shows unclaimed channel identities.
func (d *Daemon) maybeNoticeOperatorIdentity(ctx context.Context) {
	if d == nil || d.cfg == nil {
		return
	}
	if len(d.cfg.Security.OperatorSenderIDs) != 0 {
		return
	}
	if enabled := securityaudit.EnabledMessagingChannels(d.cfg.Channels); len(enabled) > 0 {
		log.Warn().
			Str("event", "missing_operator_identity").
			Strs("channels", enabled).
			Msgf("messaging channel(s) enabled (%s) with no security.operator_sender_ids configured; your own messages will receive Peer authority. Run `roboticus operator claim` or set security.operator_sender_ids.", strings.Join(enabled, ", "))
		return
	}
	if d.store == nil {
		return
	}
	candidates, err := operator.DetectCandidates(ctx, d.store, d.cfg.Agent.ID)
	if err != nil {
		return
	}
	if !shouldNoticeOperatorIdentity(len(d.cfg.Security.OperatorSenderIDs), len(candidates)) {
		return
	}
	log.Info().Msg("no operator identity configured; run `roboticus operator claim` so your own channel is recognized as the operator (currently treated as a peer)")
}

// shouldNoticeOperatorIdentity is the pure decision for the startup nudge: nudge
// only when no operator identity is configured AND a channel identity exists in
// session history (an operator the runtime is currently treating as a peer).
// Pure so the two-condition gate is testable without a store.
func shouldNoticeOperatorIdentity(operatorIDsConfigured, candidateCount int) bool {
	return operatorIDsConfigured == 0 && candidateCount > 0
}
