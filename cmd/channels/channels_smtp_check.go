// Code organization: part of package channels, split from channels.go (~500-line cap).
package channels

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/keystore"
	"roboticus/internal/mail"
	"roboticus/internal/mailruntime"
)

var smtpCheckTimeout time.Duration

var channelsSMTPCheckCmd = &cobra.Command{
	Use:   "smtp-check",
	Short: "Check SMTP connectivity, TLS, and authentication without sending mail",
	RunE: func(cmd *cobra.Command, _ []string) error {
		return runSMTPCheck(commandContext(cmd), smtpCheckTimeout, cmd.OutOrStdout())
	},
}

func runSMTPCheck(ctx context.Context, timeout time.Duration, out io.Writer) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.Channels.Email == nil {
		return fmt.Errorf("email channel is not configured")
	}
	ks, err := keystore.OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		return fmt.Errorf("open keystore: %w", err)
	}
	mailCfg, err := mailruntime.ConfigFromCore(cfg.Channels.Email, ks)
	if err != nil {
		return err
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, checkErr := mail.NewService(mailCfg).CheckSMTP(ctx)
	writeSMTPCheckReport(out, res)
	return checkErr
}

func writeSMTPCheckReport(out io.Writer, res mail.SMTPCheckResult) {
	status := "OK"
	if !res.OK {
		status = "FAILED"
	}
	_, _ = fmt.Fprintf(out, "SMTP check %s\n", status)
	_, _ = fmt.Fprintf(out, "  Host:     %s\n", res.Host)
	_, _ = fmt.Fprintf(out, "  Port:     %d\n", res.Port)
	_, _ = fmt.Fprintf(out, "  Security: %s\n", res.Security)
	if res.Error != "" {
		_, _ = fmt.Fprintf(out, "  Error:    %s\n", res.Error)
	}
}
