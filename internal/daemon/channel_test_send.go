package daemon

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// testMessagePrefix is the body of the round-trip message the "Test" button sends.
// The async round-trip test asks the operator to REPLY so two-way delivery can be
// confirmed; the [test <token>] tag lets both the operator and the correlator see
// which test a reply belongs to.
const testMessagePrefix = "Roboticus channel test — reply to this message to confirm two-way delivery."

// testMessageBody builds the outbound test message body for a given token.
func testMessageBody(token string) string {
	return testMessagePrefix + " [test " + token + "]"
}

// channelTestSender sends a real test message through a live channel adapter. It
// backs workspacestate.ChannelTestSender so the Test button performs an actual
// round-trip instead of re-reporting config. It holds the live router (adapters
// with credentials) and the config (for resolving a test recipient).
type channelTestSender struct {
	router *channel.Router
	cfg    *core.Config
}

// SendTestMessage resolves a test recipient from config, then sends an async
// round-trip test through the running adapter and registers an "awaiting" pending
// test. It returns IMMEDIATELY after the (synchronous) send call so the dashboard
// can show "waiting for your reply" rather than blocking on a human reply that may
// never come. It fails loud with a specific reason when no recipient is configured
// or the adapter is not running, so the UI shows why rather than a silent no-op.
// The returned token tags the outbound message and the registered pending test.
func (s *channelTestSender) SendTestMessage(ctx context.Context, platform string) (recipient string, token string, err error) {
	if s == nil || s.router == nil {
		return "", "", fmt.Errorf("channel router not available")
	}
	recipient, err = testRecipientFor(s.cfg, platform)
	if err != nil {
		return "", "", err
	}
	adapter := s.router.GetAdapter(platform)
	if adapter == nil {
		return "", "", fmt.Errorf("%s adapter is not running; start the daemon with this channel enabled", platform)
	}
	token = channel.NewToken()
	if err := adapter.Send(ctx, channel.OutboundMessage{
		Platform:    platform,
		RecipientID: recipient,
		Content:     testMessageBody(token),
	}); err != nil {
		return recipient, token, fmt.Errorf("send failed: %w", err)
	}
	// Register the awaiting test only after a successful send: PollAll will mark it
	// confirmed when the operator replies, or expire it to timeout after the window.
	s.router.PendingTests().Register(platform, recipient, token)
	return recipient, token, nil
}

// CancelTest marks the platform's awaiting round-trip test as cancelled. Returns
// true when there was an awaiting test to cancel (the dashboard Cancel button).
func (s *channelTestSender) CancelTest(platform string) bool {
	if s == nil || s.router == nil {
		return false
	}
	return s.router.PendingTests().Cancel(platform)
}

// PendingTests returns a snapshot of all known round-trip tests for the channels
// dashboard snapshot, keyed by platform.
func (s *channelTestSender) PendingTests() map[string]channel.PendingTest {
	if s == nil || s.router == nil {
		return nil
	}
	return s.router.PendingTests().Snapshot()
}

// testRecipientFor resolves a destination for a test message from the channel's
// configured allow-list / own address (the operator's own endpoint), or returns a
// specific error when the channel has no automatically-resolvable test target. For
// channels without an owner-style destination in config (e.g. Discord guilds,
// rooms), it says so honestly rather than guessing a wrong target.
func testRecipientFor(cfg *core.Config, platform string) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("no configuration loaded")
	}
	switch platform {
	case "telegram":
		if tg := cfg.Channels.Telegram; tg != nil && len(tg.AllowedChatIDs) > 0 {
			return strconv.FormatInt(tg.AllowedChatIDs[0], 10), nil
		}
	case "whatsapp":
		if wa := cfg.Channels.WhatsApp; wa != nil && len(wa.AllowedNumbers) > 0 {
			return wa.AllowedNumbers[0], nil
		}
	case "signal":
		if sg := cfg.Channels.Signal; sg != nil && len(sg.AllowedNumbers) > 0 {
			return sg.AllowedNumbers[0], nil
		}
	case "email":
		if em := cfg.Channels.Email; em != nil && strings.TrimSpace(em.FromAddress) != "" {
			return strings.TrimSpace(em.FromAddress), nil
		}
	default:
		return "", fmt.Errorf("automated test send is not supported for %s; verify it by sending it a message directly", platform)
	}
	// No channel-specific recipient configured — default to the AUTHORITATIVE OPERATOR
	// (their onboarding-captured operator id, then a manual trusted-sender id) so a test
	// can still be sent to the owner instead of failing with "no test recipient".
	for _, ids := range [][]string{cfg.Security.OperatorSenderIDs, cfg.Security.TrustedSenderIDs} {
		for _, id := range ids {
			if s := strings.TrimSpace(id); s != "" {
				return s, nil
			}
		}
	}
	return "", fmt.Errorf("no test recipient: set the operator id (security.operator_sender_ids), a trusted sender, or the channel's allow-list")
}
