package mail

import (
	"context"

	"github.com/rs/zerolog/log"
)

// SendLedger records which logical messages have already been handed to SMTP.
//
// THE GAP (KOP-110 (#344)): email had no dedup of any kind. Every Send minted a fresh random Message-ID, and
// nothing was checked against a prior send, so any retry of a turn that already sent mail -- including
// the cron retry chain, and including the delivery queue's own documented at-least-once resend after
// a crash between a successful Send and MarkDelivered -- produced a second, fully distinct email to
// the same recipient, undetectable by the framework.
//
// Declared here, consumer-side, so internal/mail does not depend on internal/db.
type SendLedger interface {
	// ClaimSend atomically records an intent to send under this key and reports whether THIS caller
	// won the claim. false means the message was already sent (or is being sent) and must not go out
	// again.
	//
	// It claims BEFORE the send rather than recording after, because the window this exists to close
	// is precisely the one where a send succeeded and the process died before anything could be
	// written down. A record-after ledger is blind to exactly the failure it is for.
	ClaimSend(ctx context.Context, key, recipient string) (bool, error)
	// ReleaseSend drops a claim whose send failed, so a legitimate retry is not locked out by the
	// claim its own failed attempt left behind.
	ReleaseSend(ctx context.Context, key string)
}

// SetSendLedger wires the outbox. Nil leaves the service dedup-free, which is the state for the
// CLI smoke path and tests: they have no database, and refusing to send without one would break a
// working diagnostic to protect against a duplicate that path cannot produce.
func (s *Service) SetSendLedger(ledger SendLedger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sendLedger = ledger
}

// claimSend reports whether this message may go out. A message with no key, or a service with no
// ledger, is always allowed: those are the configurations where dedup is not possible, and silently
// refusing to send would be a far worse failure than a duplicate.
//
// A ledger ERROR also allows the send, loudly. The alternative -- refusing to send when the outbox
// is unreachable -- turns a database blip into silent mail loss, and a lost message the operator was
// waiting for is worse than a duplicate they can see and delete.
func (s *Service) claimSend(ctx context.Context, msg OutboundMessage) bool {
	s.mu.Lock()
	ledger := s.sendLedger
	s.mu.Unlock()
	if ledger == nil || msg.IdempotencyKey == "" {
		return true
	}
	claimed, err := ledger.ClaimSend(ctx, msg.IdempotencyKey, msg.To)
	if err != nil {
		log.Warn().Err(err).Str("key", msg.IdempotencyKey).
			Msg("mail: outbox claim failed; sending anyway, so a duplicate is possible for this message")
		return true
	}
	if !claimed {
		log.Info().Str("key", msg.IdempotencyKey).Str("to", msg.To).
			Msg("mail: send skipped, this message was already sent under the same idempotency key")
	}
	return claimed
}

// releaseSend drops the claim after a failed send so the retry is not locked out.
func (s *Service) releaseSend(ctx context.Context, msg OutboundMessage) {
	s.mu.Lock()
	ledger := s.sendLedger
	s.mu.Unlock()
	if ledger == nil || msg.IdempotencyKey == "" {
		return
	}
	ledger.ReleaseSend(ctx, msg.IdempotencyKey)
}
