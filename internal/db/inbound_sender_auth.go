package db

import (
	"context"

	"roboticus/internal/core"
)

// InboundSenderAuthRepository owns the per-message sender-authentication record (KOP-324).
type InboundSenderAuthRepository struct {
	q Querier
}

// NewInboundSenderAuthRepository creates the repository.
func NewInboundSenderAuthRepository(q Querier) *InboundSenderAuthRepository {
	return &InboundSenderAuthRepository{q: q}
}

// RecordSenderAuth stores one row for an inbound message: the verdict, why, and the exact
// provider header bytes it rested on. The raw message is never passed in and never stored.
func (r *InboundSenderAuthRepository) RecordSenderAuth(ctx context.Context, platform, chatID, messageID string, a *core.SenderAuthResult) error {
	if a == nil {
		return nil
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO inbound_sender_auth
		 (id, platform, chat_id, message_id, authserv_id, spf, dkim, dmarc, header_from_domain,
		  from_domain, aligned, authenticated, reason, local_dkim, header)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		NewID(), platform, chatID, messageID, a.AuthservID, a.SPF, a.DKIM, a.DMARC, a.HeaderFromDomain,
		a.FromDomain, boolToInt(a.Aligned), boolToInt(a.Authenticated), a.Reason, a.LocalDKIM, a.Header)
	return err
}
