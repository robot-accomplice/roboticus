package channels

import (
	"bytes"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

func TestChannelsSMTPCheckCmd_RegisteredAndFormatsReport(t *testing.T) {
	found := false
	for _, sub := range channelsCmd.Commands() {
		if sub.Name() == "smtp-check" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected smtp-check subcommand registered under channels")
	}

	var okBuf bytes.Buffer
	writeSMTPCheckReport(&okBuf, mail.SMTPCheckResult{
		Host:     "smtp.example.com",
		Port:     587,
		Security: mail.SecurityStartTLS,
		OK:       true,
	})
	for _, want := range []string{"SMTP check OK", "smtp.example.com", "587", "starttls"} {
		if !strings.Contains(okBuf.String(), want) {
			t.Errorf("OK report missing %q:\n%s", want, okBuf.String())
		}
	}

	var errBuf bytes.Buffer
	writeSMTPCheckReport(&errBuf, mail.SMTPCheckResult{
		Host:     "smtp.example.com",
		Port:     587,
		Security: mail.SecurityStartTLS,
		OK:       false,
		Error:    "dial: connection refused",
	})
	for _, want := range []string{"SMTP check FAILED", "smtp.example.com", "587", "starttls", "dial: connection refused"} {
		if !strings.Contains(errBuf.String(), want) {
			t.Errorf("FAILED report missing %q:\n%s", want, errBuf.String())
		}
	}
}
