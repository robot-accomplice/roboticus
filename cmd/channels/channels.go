package channels

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/channelstate"
	"roboticus/internal/db"
	"roboticus/internal/workspacestate"
	"strings"

	"github.com/rs/zerolog"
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
		fmt.Println("Channels:")
		for _, channel := range channels {
			fmt.Printf("  %-15s %s\n", channel.Platform, channel.Status)
		}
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
		for _, entry := range summary.Entries {
			fmt.Printf("  [%v] platform=%v  error=%v\n",
				entry.CreatedAt, entry.Channel, entry.Error)
		}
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

			"email": `[channels]
EmailIMAPHost = "imap.example.com:993"
EmailSMTPHost = "smtp.example.com:587"
EmailAddress = "bot@example.com"
EmailPasswordEnv = "EMAIL_BOT_PASSWORD"

# Set your email password:
#   roboticus keystore set email_bot_password YOUR_PASSWORD`,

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
					fmt.Printf("%s: %s\n", platform, channel.Status)
					if channel.LastError != "" {
						fmt.Printf("  last error: %s\n", channel.LastError)
					}
					return nil
				}
			}
			fmt.Printf("%s: not configured\n", args[0])
			fmt.Printf("  note: %s\n", channelProbeNote)
			return nil
		}

		// Show all.
		if len(channels) == 0 {
			fmt.Println("No channel adapters configured.")
			return nil
		}
		fmt.Println("Channel Health:")
		for _, channel := range channels {
			fmt.Printf("  %-12s %s\n", channel.Name, channel.Status)
		}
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
	channelsCmd.AddCommand(channelsListCmd, channelsTestCmd, channelsDeadLetterCmd, channelsReplayCmd, channelsGuideCmd)
	channelsCmd.AddCommand(channelsHealthCmd, channelsConnectCmd, channelsDisconnectCmd)
	channelsCmd.Aliases = []string{"integrations"} // Rust parity: `integrations` is an alias for `channels`
}

func readLocalChannels() ([]channelstate.Channel, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, err
	}
	return channelstate.Channels(&cfg, nil), nil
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
	restoreLogLevel := suppressChannelsInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, func() {}, fmt.Errorf("open channels database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func suppressChannelsInfoLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous <= zerolog.InfoLevel {
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd != nil {
		if ctx := cmd.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}
