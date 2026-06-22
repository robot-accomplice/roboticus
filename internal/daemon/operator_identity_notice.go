package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/operator"
)

// maybeNoticeOperatorIdentity emits a one-time startup nudge for EXISTING
// instances that have channel history but have not yet claimed an operator
// identity (security.operator_sender_ids empty). v1.3.0 added operator-identity
// recognition: a claimed operator's own channel gets top authority, while an
// unclaimed operator is treated as an ordinary peer. New installs (no channel
// history) and already-claimed instances say nothing.
//
// Best-effort and non-fatal: this is a nudge, not a gate. A detection error is
// swallowed silently — failing to print a reminder must never affect startup.
func (d *Daemon) maybeNoticeOperatorIdentity(ctx context.Context) {
	if d == nil || d.store == nil || d.cfg == nil {
		return
	}
	if len(d.cfg.Security.OperatorSenderIDs) != 0 {
		return
	}
	candidates, err := operator.DetectCandidates(ctx, d.store, d.cfg.Agent.ID)
	if err != nil {
		return
	}
	if !shouldNoticeOperatorIdentity(len(d.cfg.Security.OperatorSenderIDs), len(candidates)) {
		return
	}
	log.Info().Msg("no operator identity configured — run `roboticus operator claim` so your own channel is recognized as the operator (currently treated as a peer)")
}

// shouldNoticeOperatorIdentity is the pure decision for the startup nudge: nudge
// only when no operator identity is configured AND a channel identity exists in
// session history (an operator the runtime is currently treating as a peer).
// Pure so the two-condition gate is testable without a store.
func shouldNoticeOperatorIdentity(operatorIDsConfigured, candidateCount int) bool {
	return operatorIDsConfigured == 0 && candidateCount > 0
}
