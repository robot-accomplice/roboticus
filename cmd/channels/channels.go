package channels

import (
	"context"
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/channelstate"
	"roboticus/internal/keystore"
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
		text, err := formatChannelGuide(args[0])
		if err != nil {
			return err
		}
		_, _ = fmt.Fprint(cmd.OutOrStdout(), text)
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

var channelsDisconnectYes bool

// channelsConnectCmd interactively configures a channel, stores secrets in the
// keystore with no echo, and writes validated config to roboticus.toml (KOP-385).
var channelsConnectCmd = &cobra.Command{
	Use:   "connect <platform>",
	Short: "Configure a channel adapter and store its secrets in the keystore",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return ConnectChannel(commandContext(cmd), args[0], cmd.InOrStdin(), cmd.OutOrStdout())
	},
}

// channelsDisconnectCmd removes a channel's config section and keystore secrets (KOP-385).
var channelsDisconnectCmd = &cobra.Command{
	Use:   "disconnect <platform>",
	Short: "Remove a channel adapter's config section and keystore secrets",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return DisconnectChannel(args[0], channelsDisconnectYes, cmd.InOrStdin(), cmd.OutOrStdout())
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
	channelsSMTPCheckCmd.Flags().DurationVar(&smtpCheckTimeout, "timeout", 30*time.Second, "SMTP connectivity check timeout")
	channelsDisconnectCmd.Flags().BoolVarP(&channelsDisconnectYes, "yes", "y", false, "skip confirmation prompt")
	channelsCmd.AddCommand(channelsListCmd, channelsTestCmd, channelsDeadLetterCmd, channelsReplayCmd, channelsGuideCmd, channelsMailSmokeCmd, channelsSMTPCheckCmd)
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
	ks, err := keystore.OpenKeystoreMachineForConfig(&cfg)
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
	store, closeStore, err := cmdutil.OpenStoreOptional()
	if err != nil {
		return channelstate.DeadLetterSummary{}, err
	}
	defer closeStore()
	return channelstate.ReadDeadLetters(ctx, store, limit)
}

func replayLocalDeadLetter(ctx context.Context, id string) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStoreOptional()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return channelstate.ReplayDeadLetter(ctx, store, id)
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd != nil {
		if ctx := cmd.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}
