package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/policy"
	"kopos/internal/channel"
)

// approvalNoticeTimeout bounds one Telegram send. The notice is best-effort, so a slow
// Bot API must not hold a goroutine open for long.
const approvalNoticeTimeout = 15 * time.Second

// outboundSender is the one adapter method the notifier needs, so a test can use a fake.
type outboundSender interface {
	Send(ctx context.Context, msg channel.OutboundMessage) error
}

// telegramApprovalNotifier tells the operator in Telegram that a gated tool call waits
// for a decision. Without it, a request opened by a chat turn waits unseen until it
// times out. It is best-effort: a send failure is logged and never fails the request.
type telegramApprovalNotifier struct {
	sender     outboundSender
	recipients []string // security.operator_sender_ids
}

// NotifyPending sends the notices in the background. RequestApproval calls it on the
// turn's path, and a Telegram round trip must not delay the gate.
func (n telegramApprovalNotifier) NotifyPending(req policy.ApprovalRequest) {
	go n.notify(req)
}

func (n telegramApprovalNotifier) notify(req policy.ApprovalRequest) {
	content := approvalNoticeText(req)
	for _, recipient := range n.recipients {
		ctx, cancel := context.WithTimeout(context.Background(), approvalNoticeTimeout)
		err := n.sender.Send(ctx, channel.OutboundMessage{
			Content:        content,
			RecipientID:    recipient,
			Platform:       operatorChatPlatform,
			IdempotencyKey: fmt.Sprintf("approval-notice:%s:%s", req.ID, recipient),
		})
		cancel()
		if err != nil {
			log.Warn().Err(err).Str("approval_id", req.ID).Str("recipient", recipient).
				Msg("failed to send the approval notice to Telegram (the request still waits)")
			continue
		}
		log.Info().Str("approval_id", req.ID).Str("recipient", recipient).
			Msg("approval notice sent to Telegram")
	}
}

// operatorChatPlatform is the channel that carries approval notices.
const operatorChatPlatform = "telegram"

// approvalNoticeText states the request and how to decide it. No chat command decides a
// request, so the text points at the API routes.
func approvalNoticeText(req policy.ApprovalRequest) string {
	return fmt.Sprintf("Approval needed: tool %s (request %s).\n"+
		"Approve: POST /api/approvals/%s/approve\n"+
		"Deny: POST /api/approvals/%s/deny",
		req.ToolName, req.ID, req.ID, req.ID)
}

// wireApprovalNotices installs the Telegram notifier when one can reach an operator.
func (b *daemonBuilder) wireApprovalNotices() {
	if b.approvalMgr == nil {
		return
	}
	if n := newApprovalNotifier(b.telegramSender, b.cfg.Security.OperatorSenderIDs); n != nil {
		b.approvalMgr.SetNotifier(n)
	}
}

// newApprovalNotifier returns nil when Telegram is not registered or no operator identity is
// configured. Without either, no one can receive the notice.
func newApprovalNotifier(sender outboundSender, operatorIDs []string) policy.ApprovalNotifier {
	if sender == nil || len(operatorIDs) == 0 {
		return nil
	}
	return telegramApprovalNotifier{sender: sender, recipients: operatorIDs}
}
