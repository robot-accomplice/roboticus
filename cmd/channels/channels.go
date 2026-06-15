package channels

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/channelstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/mail"
	"roboticus/internal/mailruntime"
	"roboticus/internal/workspacestate"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var channelsCmd = &cobra.Command{
	Use:   "channels",
	Short: "Manage channel adapters and dead-letter queue",
}

var channelsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List channel adapter status",
	RunE: func(cmd *cobra.Command, args []string) error {
		channels, err := readLocalChannels()
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(channels))
		for _, channel := range channels {
			rows = append(rows, []string{channel.Platform, channel.Status})
		}
		cmdutil.OutputTable([]string{"Channel", "Status"}, rows)
		return nil
	},
}

var channelsTestCmd = &cobra.Command{
	Use:   "test [platform]",
	Short: "Probe local channel configuration, not outbound delivery",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := testLocalChannel(args[0])
		if err != nil {
			return err
		}
		result.Note = channelProbeNote
		cmdutil.PrintJSON(result)
		return nil
	},
}

var channelsDeadLetterCmd = &cobra.Command{
	Use:   "dead-letter",
	Short: "View dead-letter queue entries",
	RunE: func(cmd *cobra.Command, args []string) error {
		summary, err := readLocalDeadLetters(commandContext(cmd), 50)
		if err != nil {
			return err
		}
		if len(summary.Entries) == 0 {
			fmt.Println("Dead-letter queue is empty.")
			return nil
		}
		rows := make([][]string, 0, len(summary.Entries))
		for _, entry := range summary.Entries {
			rows = append(rows, []string{entry.CreatedAt, entry.Channel, entry.Error})
		}
		cmdutil.OutputTable([]string{"Created", "Channel", "Error"}, rows)
		return nil
	},
}

var channelsReplayCmd = &cobra.Command{
	Use:   "replay [id]",
	Short: "Replay a dead-letter queue entry",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := replayLocalDeadLetter(commandContext(cmd), args[0])
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(result)
		return nil
	},
}

var mailSmokeOptions struct {
	protocol      string
	poll          bool
	sendTo        string
	subject       string
	subjectFilter string
	body          string
	imapSearch    string
	timeout       time.Duration
}

const defaultMailSmokeSubject = "Roboticus mail smoke"
const defaultMailSmokeBody = "Roboticus mail smoke test."

var channelsMailSmokeCmd = &cobra.Command{
	Use:   "mail-smoke",
	Short: "Run live mail smoke through the shared mail service",
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := runMailSmoke(commandContext(cmd), mailSmokeOptions)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(result)
		return nil
	},
}

var channelsGuideCmd = &cobra.Command{
	Use:   "guide <platform>",
	Short: "Show configuration guide for a channel adapter",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		guides := map[string]string{
			"telegram": `[channels]
TelegramTokenEnv = "TELEGRAM_BOT_TOKEN"
TelegramAllowedChatIDs = []

# Set your bot token:
#   roboticus keystore set telegram_bot_token YOUR_TOKEN`,

			"discord": `[channels]
DiscordTokenEnv = "DISCORD_BOT_TOKEN"
DiscordAllowedGuildIDs = []

# Set your bot token:
#   roboticus keystore set discord_bot_token YOUR_TOKEN`,

			"whatsapp": `[channels]
WhatsAppTokenEnv = "WHATSAPP_API_TOKEN"
WhatsAppPhoneNumberID = ""
WhatsAppVerifyToken = ""

# Set your API token:
#   roboticus keystore set whatsapp_api_token YOUR_TOKEN`,

			"signal": `[channels]
SignalCLIPath = "/usr/local/bin/signal-cli"
SignalPhoneNumber = "+1234567890"

# Register your Signal number:
#   signal-cli -u +1234567890 register
#   signal-cli -u +1234567890 verify CODE`,

			"email": `[channels.email]
enabled = true
imap_host = "imap.example.com"
imap_port = 993
imap_security = "auto"
pop3_host = ""
pop3_port = 995
pop3_security = "auto"
smtp_host = "smtp.example.com"
smtp_port = 587
smtp_security = "auto"
username = "bot@example.com"
from_address = "bot@example.com"
allowed_senders = ["operator@example.com"]

# Security modes: auto, tls, plain, starttls. A local bridge (e.g. Proton
# Bridge on 127.0.0.1) uses starttls, e.g.:
#   imap_host = "127.0.0.1", imap_port = 1143, imap_security = "starttls"
#   smtp_host = "127.0.0.1", smtp_port = 1025, smtp_security = "starttls"
#
# Store your email or Proton Bridge password in the local keystore:
#   roboticus keystore set email_password
#
# Validate against a live mailbox:
#   roboticus channels mail-smoke --poll --protocol imap
#   roboticus channels mail-smoke --send-to operator@example.com`,

			"matrix": `[channels]
MatrixHomeserver = "https://matrix.example.com"
MatrixUserID = "@bot:example.com"
MatrixAccessTokenEnv = "MATRIX_ACCESS_TOKEN"

# Set your access token:
#   roboticus keystore set matrix_access_token YOUR_TOKEN`,
		}

		platform := strings.ToLower(args[0])
		guide, ok := guides[platform]
		if !ok {
			available := make([]string, 0, len(guides))
			for k := range guides {
				available = append(available, k)
			}
			return fmt.Errorf("no guide for platform %q (available: %s)", platform, strings.Join(available, ", "))
		}
		fmt.Printf("Configuration guide for %s:\n\n%s\n", platform, guide)
		return nil
	},
}

// channelsHealthCmd checks connectivity of channel adapters.
// Rust parity: `integrations health`.
var channelsHealthCmd = &cobra.Command{
	Use:   "health [platform]",
	Short: "Show local channel configuration state",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		channels, err := readLocalChannels()
		if err != nil {
			return err
		}
		if len(args) > 0 {
			// Filter to specific platform.
			platform := strings.ToLower(args[0])
			for _, channel := range channels {
				if strings.ToLower(channel.Name) == platform || strings.ToLower(channel.Platform) == platform {
					printChannelField("Channel", platform)
					printChannelField("Status", channel.Status)
					if channel.LastError != "" {
						printChannelField("Last error", channel.LastError)
					}
					return nil
				}
			}
			printChannelField("Channel", args[0])
			printChannelField("Status", "not configured")
			printChannelField("Note", channelProbeNote)
			return nil
		}

		// Show all.
		if len(channels) == 0 {
			fmt.Println("No channel adapters configured.")
			return nil
		}
		rows := make([][]string, 0, len(channels))
		for _, channel := range channels {
			rows = append(rows, []string{channel.Name, channel.Status})
		}
		cmdutil.OutputTable([]string{"Channel", "Status"}, rows)
		return nil
	},
}

const channelProbeNote = "configuration probe only; outbound delivery requires a live channel send or dead-letter worker evidence"

// channelsConnectCmd attempts to establish a channel connection.
// Currently, channel adapters are started at boot — runtime connect/disconnect
// requires adapter lifecycle management which is not yet implemented.
var channelsConnectCmd = &cobra.Command{
	Use:   "connect <platform>",
	Short: "Connect a channel adapter (requires restart for most adapters)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Printf("Channel adapters are currently managed at startup.\n")
		fmt.Printf("To enable %s, configure its credentials and restart: roboticus serve\n", args[0])
		fmt.Printf("Use `roboticus channels guide %s` for setup instructions.\n", args[0])
		return nil
	},
}

// channelsDisconnectCmd closes a channel connection.
var channelsDisconnectCmd = &cobra.Command{
	Use:   "disconnect <platform>",
	Short: "Disconnect a channel adapter (requires restart for most adapters)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Printf("Channel adapters are currently managed at startup.\n")
		fmt.Printf("To disable %s, remove its credentials and restart: roboticus serve\n", args[0])
		return nil
	},
}

func init() {
	channelsMailSmokeCmd.Flags().StringVar(&mailSmokeOptions.protocol, "protocol", mailruntime.ProtocolAuto, "receive protocol to smoke: auto, imap, or pop3")
	channelsMailSmokeCmd.Flags().BoolVar(&mailSmokeOptions.poll, "poll", false, "poll the configured receive endpoint once")
	channelsMailSmokeCmd.Flags().StringVar(&mailSmokeOptions.sendTo, "send-to", "", "send a smoke message to this recipient over SMTP")
	channelsMailSmokeCmd.Flags().StringVar(&mailSmokeOptions.subject, "subject", defaultMailSmokeSubject, "subject for SMTP smoke message")
	channelsMailSmokeCmd.Flags().StringVar(&mailSmokeOptions.subjectFilter, "subject-filter", "", "only count received messages whose subject contains this value")
	channelsMailSmokeCmd.Flags().StringVar(&mailSmokeOptions.imapSearch, "imap-search", mail.IMAPSearchUnseen, "IMAP search mode for polling: unseen or all")
	channelsMailSmokeCmd.Flags().StringVar(&mailSmokeOptions.body, "body", defaultMailSmokeBody, "body for SMTP smoke message")
	channelsMailSmokeCmd.Flags().DurationVar(&mailSmokeOptions.timeout, "timeout", 30*time.Second, "mail smoke timeout")
	channelsCmd.AddCommand(channelsListCmd, channelsTestCmd, channelsDeadLetterCmd, channelsReplayCmd, channelsGuideCmd, channelsMailSmokeCmd)
	channelsCmd.AddCommand(channelsHealthCmd, channelsConnectCmd, channelsDisconnectCmd)
	channelsCmd.Aliases = []string{"integrations"} // Rust parity: `integrations` is an alias for `channels`
}

func printChannelField(label, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("", label, value, 10))
}

func readLocalChannels() ([]channelstate.Channel, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, err
	}
	ks, err := core.OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		return nil, err
	}
	return channelstate.Channels(&cfg, ks), nil
}

func testLocalChannel(platform string) (workspacestate.ChannelProbe, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return workspacestate.ChannelProbe{}, err
	}
	return workspacestate.TestChannel(&cfg, platform)
}

func readLocalDeadLetters(ctx context.Context, limit int) (channelstate.DeadLetterSummary, error) {
	store, closeStore, err := openChannelsStore()
	if err != nil {
		return channelstate.DeadLetterSummary{}, err
	}
	defer closeStore()
	return channelstate.ReadDeadLetters(ctx, store, limit)
}

func replayLocalDeadLetter(ctx context.Context, id string) (map[string]any, error) {
	store, closeStore, err := openChannelsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return channelstate.ReplayDeadLetter(ctx, store, id)
}

func openChannelsStore() (*db.Store, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		return nil, func() {}, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, func() {}, nil
		}
		return nil, func() {}, fmt.Errorf("read channels database: %w", err)
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return nil, func() {}, fmt.Errorf("open channels database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd != nil {
		if ctx := cmd.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}
