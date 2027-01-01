package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
)

// recordSenderAuth stores the sender-authentication result of one inbound message (the Rule 13
// audit record). A failed write is logged and reported, and the message still runs: the verdict is
// already enforced from the in-memory claim, so losing the record must not lose the message or
// raise anyone's authority.
func (d *Daemon) recordSenderAuth(ctx context.Context, msg channel.InboundMessage) {
	if msg.SenderAuth == nil || d.store == nil {
		return
	}
	err := db.NewInboundSenderAuthRepository(d.store).RecordSenderAuth(ctx, msg.Platform, msg.ChatID, msg.ID, msg.SenderAuth)
	if err == nil {
		return
	}
	log.Warn().Err(err).Str("platform", msg.Platform).Str("message_id", msg.ID).Msg("sender auth record failed; message still processed")
	if d.errBus != nil {
		d.errBus.ReportIfErr(err, "daemon", "inbound_sender_auth_record", errbus.SevWarning)
	}
}
