package channels

import (
	"testing"

	"roboticus/internal/mailsim"

	"github.com/pelletier/go-toml/v2"
)

// mailSimConfig is the part of the engine config the printed block must fill.
type mailSimConfig struct {
	Channels struct {
		Email struct {
			Enabled        bool     `toml:"enabled"`
			SMTPPort       int      `toml:"smtp_port"`
			IMAPPort       int      `toml:"imap_port"`
			SMTPSecurity   string   `toml:"smtp_security"`
			IMAPSecurity   string   `toml:"imap_security"`
			AllowedSenders []string `toml:"allowed_senders"`
		} `toml:"email"`
	} `toml:"channels"`
}

// The command prints config for an operator to paste. It must parse as TOML and
// it must carry the ports the servers actually bound: an ephemeral port is only
// known after the bind, so a block built from the flag values would be wrong.
func TestMailSimConfigBlockCarriesTheBoundPorts(t *testing.T) {
	mb := mailsim.NewMailbox()
	mb.Inject("zack@example.com", "Board pack", "body")

	smtpSrv, err := mailsim.ListenSMTP(mb, 0)
	if err != nil {
		t.Fatalf("ListenSMTP: %v", err)
	}
	t.Cleanup(func() { _ = smtpSrv.Close() })

	imapSrv, err := mailsim.ListenIMAP(mb, 0)
	if err != nil {
		t.Fatalf("ListenIMAP: %v", err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	if smtpSrv.Port() == 0 || imapSrv.Port() == 0 || smtpSrv.Port() == imapSrv.Port() {
		t.Fatalf("ports = %d and %d, want two different bound ports", smtpSrv.Port(), imapSrv.Port())
	}

	var got mailSimConfig
	block := mailSimConfigBlock(smtpSrv.Port(), imapSrv.Port(), mb.Senders())
	if err := toml.Unmarshal([]byte(block), &got); err != nil {
		t.Fatalf("the printed block is not valid TOML: %v\n%s", err, block)
	}

	email := got.Channels.Email
	if email.SMTPPort != smtpSrv.Port() || email.IMAPPort != imapSrv.Port() {
		t.Fatalf("ports in the block = %d and %d, want the bound %d and %d",
			email.SMTPPort, email.IMAPPort, smtpSrv.Port(), imapSrv.Port())
	}
	// The simulator holds no certificate. Any other mode makes the client open a
	// TLS connection the simulator cannot answer.
	if email.SMTPSecurity != "plain" || email.IMAPSecurity != "plain" {
		t.Fatalf("security = %q and %q, want plain for both", email.SMTPSecurity, email.IMAPSecurity)
	}
	// The mail runtime denies an empty allowlist, so the block must name the
	// fixture senders. Without them every polled message is dropped.
	if len(email.AllowedSenders) != 1 || email.AllowedSenders[0] != "zack@example.com" {
		t.Fatalf("allowed_senders = %v, want the fixture sender", email.AllowedSenders)
	}
}

// An empty inbox still prints valid TOML. The block carries a comment that says
// why nothing will be delivered, because an empty allowlist drops every message.
func TestMailSimConfigBlockWithNoSenders(t *testing.T) {
	var got mailSimConfig
	block := mailSimConfigBlock(2525, 1143, nil)
	if err := toml.Unmarshal([]byte(block), &got); err != nil {
		t.Fatalf("the printed block is not valid TOML: %v\n%s", err, block)
	}
	if len(got.Channels.Email.AllowedSenders) != 0 {
		t.Fatalf("allowed_senders = %v, want an empty list", got.Channels.Email.AllowedSenders)
	}
}

// With no fixture the command starts on an empty mailbox rather than failing.
func TestLoadMailSimMailboxWithoutAFixture(t *testing.T) {
	mb, err := loadMailSimMailbox("  ")
	if err != nil {
		t.Fatalf("loadMailSimMailbox: %v", err)
	}
	if len(mb.Senders()) != 0 {
		t.Fatalf("Senders() = %v, want an empty mailbox", mb.Senders())
	}
}
