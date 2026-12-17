package mail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
)

// Outcomes recorded against a claim. db owns the stored values, because its own SQL reads them;
// maildb maps each of these to its stored value and refuses any other.
const (
	OutcomeClaimed  = "claimed"  // the claim was taken and the send has not finished
	OutcomeReleased = "released" // the server provably never accepted the message; a retry may send
	OutcomeSent     = "sent"     // the server accepted the message
	// OutcomeUnknown is a send whose result cannot be known: the body was written but the server's
	// final reply never arrived. Only a human can resolve it (check the sent folder), so the claim
	// is kept and the row is excluded from age pruning.
	OutcomeUnknown = "unknown"
)

// ClaimStatus is the verdict of a ClaimSend.
type ClaimStatus int

const (
	// ClaimWon means THIS caller owns the send.
	ClaimWon ClaimStatus = iota
	// ClaimDuplicate means the same key AND the same payload were already claimed: the message is
	// already sent, or being sent, and must not go out again.
	ClaimDuplicate
	// ClaimPayloadMismatch means the key was already claimed for DIFFERENT content. The key is
	// being reused for another message, which is never a retry.
	ClaimPayloadMismatch
)

var (
	// ErrLedgerUnavailable means a wired ledger could not answer. The send is stopped: without the
	// answer there is no way to tell a first send from a duplicate.
	ErrLedgerUnavailable = errors.New("mail send ledger unavailable")
	// ErrPayloadMismatch means the idempotency key was already used for different content.
	ErrPayloadMismatch = errors.New("mail idempotency key reused for a different payload")
	// ErrSendOutcomeUnknown means the server may or may not have accepted the message. The claim is
	// kept so a retry cannot send a second copy.
	ErrSendOutcomeUnknown = errors.New("mail send outcome unknown")
	// ErrSendNotAccepted means the server refused the message before any body byte was written, so
	// no copy went out and the claim was released. It is the only send error a caller may retry.
	ErrSendNotAccepted = errors.New("mail not accepted by the server")
	// ErrSendRefused comes with ErrSendNotAccepted when a retry cannot succeed: the server gave a
	// permanent (5xx) answer, or the mail settings are wrong (a certificate, the TLS mode, a
	// login the client will not send). Only a change of settings or recipient can fix it.
	ErrSendRefused = errors.New("mail refused for a reason a retry cannot change")
	// ErrUnsafeHeader means a header value held a CR or LF. Written raw, it would end the header and
	// let the value add headers of its own, such as a Bcc.
	ErrUnsafeHeader = errors.New("mail header value contains a line break")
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
	// ClaimSend atomically records an intent to send under this key, bound to payloadHash, and
	// reports who owns the send (see ClaimStatus). A claim whose earlier send was released and
	// whose payload is unchanged is won again.
	//
	// It claims BEFORE the send rather than recording after, because the window this exists to close
	// is precisely the one where a send succeeded and the process died before anything could be
	// written down. A record-after ledger is blind to exactly the failure it is for.
	ClaimSend(ctx context.Context, key, recipient, payloadHash string) (ClaimStatus, error)
	// RecordOutcome writes what became of a claim, with the exact error text (empty when there was
	// none). Releasing a claim is an outcome ("released"), not a delete, so the failed attempt
	// stays on record for root-cause analysis.
	RecordOutcome(ctx context.Context, key, outcome, detail string) error
}

// SetSendLedger wires the outbox. Nil leaves the service dedup-free, which is the state for the
// CLI smoke path and tests: they have no database, and refusing to send without one would break a
// working diagnostic to protect against a duplicate that path cannot produce.
func (s *Service) SetSendLedger(ledger SendLedger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sendLedger = ledger
}

// PayloadHash identifies the CONTENT of a message: recipient, From address, subject and body, plus
// the approval id when there is one. It is what binds a claim to the message that was approved.
//
// Message-ID, Date, In-Reply-To and References are deliberately NOT hashed. Send mints a fresh
// Message-ID and Date on every attempt and derives the threading headers from earlier sends, so
// they differ between an attempt and its own retry. Hashing them would make every legitimate retry
// look like a different message and be refused.
//
// Each field is length-prefixed so that moving text across a field boundary (a subject that ends
// where a body begins) cannot produce the same bytes. The approval id is hashed only when set, so
// a message with no approval keeps one stable hash.
func PayloadHash(to, from, subject, body, approvalID string) string {
	h := sha256.New()
	fields := []string{to, from, subject, body}
	if approvalID != "" {
		fields = append(fields, approvalID)
	}
	for _, f := range fields {
		h.Write([]byte(strconv.Itoa(len(f))))
		h.Write([]byte{':'})
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RecipientsField is the recipient value PayloadHash binds: the To address and, when set, the CC
// list. A CC changes who gets the message, so it must change the claim. With no CC it returns to
// unchanged, so every claim made before CC existed keeps its hash.
func RecipientsField(to string, cc []string) string {
	if len(cc) == 0 {
		return to
	}
	return to + "\x00cc:" + strings.Join(cc, ",")
}

// claimSend reports whether this message may go out. A message with no key, or a service with no
// ledger, is always allowed: those are the two configurations that cannot produce a duplicate (no
// key means no logical message to repeat, no ledger means nothing to consult), so refusing to send
// there would only break callers that have nothing to offer.
//
// A wired ledger that ERRORS stops the send with ErrLedgerUnavailable. With the ledger unable to
// answer, "first send" and "duplicate" look identical, and sending anyway is a guess that is wrong
// exactly on the retry and crash paths the ledger exists for. The failure is loud and the caller
// keeps the message: the delivery queue requeues it, so the cost is a delay, not a lost message.
func (s *Service) claimSend(ctx context.Context, msg OutboundMessage, payloadHash string) (bool, error) {
	s.mu.Lock()
	ledger := s.sendLedger
	s.mu.Unlock()
	if ledger == nil || msg.IdempotencyKey == "" {
		return true, nil
	}
	status, err := ledger.ClaimSend(ctx, msg.IdempotencyKey, msg.To, payloadHash)
	if err != nil {
		log.Error().Err(err).Str("key", msg.IdempotencyKey).Str("to", msg.To).Str("payload_hash", payloadHash).
			Str("error_text", err.Error()).
			Msg("mail: send ledger claim failed; send stopped, nothing was handed to SMTP")
		return false, fmt.Errorf("%w: %s", ErrLedgerUnavailable, err.Error())
	}
	switch status {
	case ClaimDuplicate:
		log.Info().Str("key", msg.IdempotencyKey).Str("to", msg.To).Str("payload_hash", payloadHash).
			Msg("mail: send skipped, this message was already sent under the same idempotency key")
		return false, nil
	case ClaimPayloadMismatch:
		log.Error().Str("key", msg.IdempotencyKey).Str("to", msg.To).Str("payload_hash", payloadHash).
			Msg("mail: send refused, the idempotency key was already claimed for a different payload")
		return false, fmt.Errorf("%w: key %q, payload hash %s", ErrPayloadMismatch, msg.IdempotencyKey, payloadHash)
	}
	log.Info().Str("key", msg.IdempotencyKey).Str("to", msg.To).Str("payload_hash", payloadHash).
		Str("outcome", OutcomeClaimed).Msg("mail: send claimed")
	return true, nil
}

// recordOutcome writes a claim's outcome. A failure to write is logged at error level with the
// exact text rather than returned: the send's own result is what the caller must see, and an
// outcome that could not be recorded must not replace it. The log line carries the outcome and
// detail that were lost, so the record can be rebuilt by hand.
func (s *Service) recordOutcome(ctx context.Context, msg OutboundMessage, outcome, detail string) {
	s.mu.Lock()
	ledger := s.sendLedger
	s.mu.Unlock()
	if ledger == nil || msg.IdempotencyKey == "" {
		return
	}
	ev := log.Info()
	if outcome == OutcomeUnknown {
		ev = log.Warn()
	}
	ev.Str("key", msg.IdempotencyKey).Str("to", msg.To).Str("outcome", outcome).Str("detail", detail).
		Msg("mail: send outcome")
	if err := ledger.RecordOutcome(ctx, msg.IdempotencyKey, outcome, detail); err != nil {
		log.Error().Err(err).Str("key", msg.IdempotencyKey).Str("outcome", outcome).Str("detail", detail).
			Str("error_text", err.Error()).
			Msg("mail: failed to record the send outcome in the ledger; the row still says claimed")
	}
}
