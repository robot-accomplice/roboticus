// Code organization: part of package channels, split from channels.go (~500-line cap).
package channels

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"roboticus/internal/mailsim"

	"github.com/spf13/cobra"
)

type mailSimRunOptions struct {
	fixture  string
	smtpPort int
	imapPort int
}

var mailSimOptions mailSimRunOptions

var channelsMailSimCmd = &cobra.Command{
	Use:   "mail-sim",
	Short: "Run a local fake SMTP and IMAP server for mail channel testing",
	Long: `Run a local fake SMTP and IMAP server.

The servers answer only what the engine's own mail client sends. They hold no
certificate and speak plain text, so the engine config must set
smtp_security = "plain" and imap_security = "plain". The command prints the
config block to paste, with the ports it bound.

Use it to exercise the email channel without a real mailbox or real
credentials. It is a test tool and it has no authentication: do not expose it
outside the local machine.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runMailSim(mailSimOptions)
	},
}

func runMailSim(opts mailSimRunOptions) error {
	mb, err := loadMailSimMailbox(opts.fixture)
	if err != nil {
		return err
	}

	smtpSrv, err := mailsim.ListenSMTP(mb, opts.smtpPort)
	if err != nil {
		return err
	}
	defer func() { _ = smtpSrv.Close() }()

	imapSrv, err := mailsim.ListenIMAP(mb, opts.imapPort)
	if err != nil {
		return err
	}
	defer func() { _ = imapSrv.Close() }()

	fmt.Print(mailSimConfigBlock(smtpSrv.Port(), imapSrv.Port(), mb.Senders()))
	fmt.Fprintln(os.Stderr, "mail-sim is running. Press Ctrl-C to stop.")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Fprintln(os.Stderr, "mail-sim stopped.")
	return nil
}

func loadMailSimMailbox(fixture string) (*mailsim.Mailbox, error) {
	if strings.TrimSpace(fixture) == "" {
		return mailsim.NewMailbox(), nil
	}
	return mailsim.LoadFixture(fixture)
}

// mailSimConfigBlock is the config the engine needs to reach these servers.
// allowed_senders lists the fixture senders, because the mail runtime denies an
// empty allowlist. Without the list the poll finds the messages and drops every
// one of them.
func mailSimConfigBlock(smtpPort, imapPort int, senders []string) string {
	var b strings.Builder
	b.WriteString("[channels.email]\n")
	b.WriteString("enabled = true\n")
	b.WriteString("from_address = \"assistant@example.test\"\n")
	b.WriteString("smtp_host = \"127.0.0.1\"\n")
	fmt.Fprintf(&b, "smtp_port = %d\n", smtpPort)
	b.WriteString("smtp_security = \"plain\"\n")
	b.WriteString("imap_host = \"127.0.0.1\"\n")
	fmt.Fprintf(&b, "imap_port = %d\n", imapPort)
	b.WriteString("imap_security = \"plain\"\n")
	b.WriteString("username = \"simulator\"\n")
	b.WriteString("allowed_senders = [")
	for i, sender := range senders {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", sender)
	}
	b.WriteString("]\n")
	if len(senders) == 0 {
		b.WriteString("# allowed_senders is empty, so every inbound message is dropped.\n")
		b.WriteString("# Seed an inbox with --fixture, or add the senders you will test with.\n")
	}
	return b.String()
}

func init() {
	channelsMailSimCmd.Flags().StringVar(&mailSimOptions.fixture, "fixture", "", "TOML file that seeds the inbox and the scripted failures")
	channelsMailSimCmd.Flags().IntVar(&mailSimOptions.smtpPort, "smtp-port", 0, "SMTP port to bind, 0 selects a free port")
	channelsMailSimCmd.Flags().IntVar(&mailSimOptions.imapPort, "imap-port", 0, "IMAP port to bind, 0 selects a free port")
	channelsCmd.AddCommand(channelsMailSimCmd)
}
