package channels

import (
	"fmt"
	"sort"
	"strings"
)

// channelGuides holds the loader-validated TOML snippet and setup instructions
// for every supported channel platform (KOP-386). Every snippet is tested with
// strict TOML decoding (DisallowUnknownFields) and core.Config.Validate.
var channelGuides = map[string]string{
	"telegram": `[channels.telegram]
enabled = true
token_ref = "telegram_bot_token"
allowed_chat_ids = []

# Store your bot token in the local keystore (no echo):
#   roboticus keystore set telegram_bot_token
#
# Or run the guided flow:
#   roboticus channels connect telegram
#
# Finding allowed_chat_ids:
#   Send a message to your bot, then inspect the WARN line in the roboticus serve log
#   (or run ` + "`roboticus operator claim`" + ` after allowing the chat).`,

	"slack": `[channels.slack]
enabled = true
mode = "user"
allowed_channel_ids = []
allowed_user_ids = []

# mode is required ("user" or "bot"):
#   - mode = "user" (recommended for EA): uses the agent's own Slack user account
#     (xoxp- token stored as slack_user_token). Message search works only in user mode.
#   - mode = "bot": uses the app's bot user (xoxb- token stored as slack_bot_token).
#     Cannot search Slack messages.
#
# Both modes use Socket Mode (outbound WebSocket, no inbound port) and require
# an app-level token (xapp- with connections:write) stored as slack_app_token.
#
# Store tokens in the local keystore (no echo):
#   roboticus keystore set slack_user_token   # user mode (xoxp-...)
#   roboticus keystore set slack_bot_token    # bot mode  (xoxb-...)
#   roboticus keystore set slack_app_token    # both modes (xapp-...)
#
# Both allowlists empty admits nobody. Add your Slack user ID (U...) to allowed_user_ids.`,

	"email": `[channels.email]
enabled = true
imap_host = "imap.gmail.com"
imap_port = 993
imap_security = "tls"
smtp_host = "smtp.gmail.com"
smtp_port = 465
smtp_security = "tls"
username = "agent@example.com"
from_address = "agent@example.com"
allowed_senders = ["operator@example.com"]
authserv_id = "mx.google.com"
use_oauth2 = false
oauth2_token_url = ""
oauth2_client_id = ""

[dkim]
enabled = true

# Google Workspace / Gmail:
#   - IMAP/SMTP reject normal account passwords. Use either:
#     (a) an App Password (requires 2-Step Verification):
#         roboticus keystore set email_password
#     (b) XOAUTH2 (set use_oauth2 = true, oauth2_token_url = "https://oauth2.googleapis.com/token",
#         oauth2_client_id = "<client-id>"):
#         roboticus keystore set email_oauth2_refresh_token
#         roboticus keystore set email_oauth2_client_secret
#   - Set authserv_id (e.g. "mx.google.com") AND [dkim] enabled = true so authenticated
#     operator mail receives Operator authority instead of being capped at Peer authority.
#
# Local bridge (e.g. Proton Bridge on 127.0.0.1):
#   imap_host = "127.0.0.1", imap_port = 1143, imap_security = "starttls"
#   smtp_host = "127.0.0.1", smtp_port = 1025, smtp_security = "starttls"
#
# Validate against a live mailbox:
#   roboticus channels mail-smoke --poll --protocol imap
#   roboticus channels mail-smoke --send-to operator@example.com`,

	"calendar": `[channels.calendar]
enabled = true
caldav_url = "https://apidata.googleusercontent.com/caldav/v2/agent@example.com/events"
username = "agent@example.com"
credential_ref = "calendar_password"
use_oauth2 = false
oauth2_token_url = ""
oauth2_client_id = ""
time_zone = "UTC"
working_hours = "Mon-Fri 09:00-17:00"
proposed_slot_count = 3

# Password / App Password auth (default):
#   roboticus keystore set calendar_password
#
# OAuth2 auth (set use_oauth2 = true, oauth2_token_url, oauth2_client_id):
#   roboticus keystore set calendar_oauth2_refresh_token
#   roboticus keystore set calendar_oauth2_client_secret
#
# Or run the guided flow:
#   roboticus channels connect calendar`,

	"discord": `[channels.discord]
enabled = true
token_ref = "discord_bot_token"
allowed_guild_ids = []

# Store your bot token in the local keystore (no echo):
#   roboticus keystore set discord_bot_token`,

	"whatsapp": `[channels.whatsapp]
enabled = true
token_ref = "whatsapp_api_token"
phone_number_id = ""
verify_token = ""
allowed_numbers = []

# Store your Cloud API access token in the local keystore (no echo):
#   roboticus keystore set whatsapp_api_token`,

	"signal": `[channels.signal]
enabled = true
phone_number = "+1234567890"
daemon_url = "http://127.0.0.1:8080"
allowed_numbers = []

# Register your Signal number with signal-cli before starting the daemon:
#   signal-cli -u +1234567890 register
#   signal-cli -u +1234567890 verify CODE`,

	"matrix": `[matrix]
enabled = true
homeserver_url = "https://matrix.example.com"
allowed_rooms = []

# Store your access token in the local keystore (no echo):
#   roboticus keystore set matrix_access_token`,
}

// supportedGuidePlatforms returns the sorted list of platforms that have guides.
func supportedGuidePlatforms() []string {
	out := make([]string, 0, len(channelGuides))
	for k := range channelGuides {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func formatChannelGuide(platform string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(platform))
	guide, ok := channelGuides[p]
	if !ok {
		return "", fmt.Errorf("no guide for platform %q (available: %s)", p, strings.Join(supportedGuidePlatforms(), ", "))
	}
	return fmt.Sprintf(
		"Configuration guide for %s:\n\n%s\n\n# Operator identity (required so your own messages receive Operator authority, not Peer):\n#   Set security.operator_sender_ids = [\"%s:<your-sender-id>\"] in roboticus.toml\n#   or run: roboticus operator claim\n",
		p, guide, p,
	), nil
}
