package daemon

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// testMessageContent is the body of the round-trip message the "Test" button sends
// so the operator can confirm an integration actually delivers, end to end.
const testMessageContent = "Roboticus test message: this integration is configured and can deliver. (You can ignore this.)"

// channelTestSender sends a real test message through a live channel adapter. It
// backs workspacestate.ChannelTestSender so the Test button performs an actual
// round-trip instead of re-reporting config. It holds the live router (adapters
// with credentials) and the config (for resolving a test recipient).
type channelTestSender struct {
	router *channel.Router
	cfg    *core.Config
}

// SendTestMessage resolves a test recipient from config, then sends through the
// running adapter. It fails loud with a specific reason when no recipient is
// configured or the adapter is not running, so the UI shows why rather than a
// silent no-op.
func (s *channelTestSender) SendTestMessage(ctx context.Context, platform string) (string, error) {
	if s == nil || s.router == nil {
		return "", fmt.Errorf("channel router not available")
	}
	recipient, err := testRecipientFor(s.cfg, platform)
	if err != nil {
		return "", err
	}
	adapter := s.router.GetAdapter(platform)
	if adapter == nil {
		return "", fmt.Errorf("%s adapter is not running; start the daemon with this channel enabled", platform)
	}
	if err := adapter.Send(ctx, channel.OutboundMessage{
		Platform:    platform,
		RecipientID: recipient,
		Content:     testMessageContent,
	}); err != nil {
		return recipient, fmt.Errorf("send failed: %w", err)
	}
	return recipient, nil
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
		return "", fmt.Errorf("no test recipient: set channels.telegram.allowed_chat_ids")
	case "whatsapp":
		if wa := cfg.Channels.WhatsApp; wa != nil && len(wa.AllowedNumbers) > 0 {
			return wa.AllowedNumbers[0], nil
		}
		return "", fmt.Errorf("no test recipient: set channels.whatsapp.allowed_numbers")
	case "signal":
		if sg := cfg.Channels.Signal; sg != nil && len(sg.AllowedNumbers) > 0 {
			return sg.AllowedNumbers[0], nil
		}
		return "", fmt.Errorf("no test recipient: set channels.signal.allowed_numbers")
	case "email":
		if em := cfg.Channels.Email; em != nil && strings.TrimSpace(em.FromAddress) != "" {
			return strings.TrimSpace(em.FromAddress), nil
		}
		return "", fmt.Errorf("no test recipient: set channels.email.from_address")
	default:
		return "", fmt.Errorf("automated test send is not supported for %s; verify it by sending it a message directly", platform)
	}
}
