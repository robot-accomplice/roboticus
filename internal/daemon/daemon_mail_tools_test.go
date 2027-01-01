package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/mailsim"
)

// imapSim starts an IMAP simulator over mb and returns its port.
func imapSim(t *testing.T, mb *mailsim.Mailbox) int {
	t.Helper()
	srv, err := mailsim.ListenIMAP(mb, 0)
	if err != nil {
		t.Fatalf("ListenIMAP: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv.Port()
}

// The operator asks the agent to search the "work" mailbox. The boot wiring must give the tool a
// connection to that account's server, not the primary one: a wrong wire here reads, moves or
// archives mail in a mailbox the operator did not name. Each account gets its own simulator, and
// each simulator holds a message the other does not.
func TestRegisterMailToolsRoutesEachAccountToItsOwnServer(t *testing.T) {
	primary, work := mailsim.NewMailbox(), mailsim.NewMailbox()
	primary.Inject("zack@example.com", "Primary only", "in the primary mailbox")
	work.Inject("ana@example.com", "Work only", "in the work mailbox")

	emailCfg := &core.EmailConfig{
		Enabled: true, IMAPHost: "127.0.0.1", IMAPPort: imapSim(t, primary), IMAPSecurity: core.MailSecurityPlain,
		Username: "assistant",
		Accounts: map[string]core.EmailAccountConfig{
			"work": {IMAPHost: "127.0.0.1", IMAPPort: imapSim(t, work), IMAPSecurity: core.MailSecurityPlain, Username: "assistant"},
		},
	}
	reg := agent.NewToolRegistry()
	registerMailTools(reg, emailCfg, nil, nil, nil)

	search := reg.Get("search_mail")
	if search == nil {
		t.Fatalf("search_mail is not registered; tools = %v", reg.Names())
	}
	for _, tt := range []struct{ account, want, notWant string }{
		{"work", "Work only", "Primary only"},
		{"", "Primary only", "Work only"},
	} {
		res, err := search.Execute(context.Background(), `{"account":"`+tt.account+`"}`, nil)
		if err != nil {
			t.Fatalf("search_mail account %q: %v", tt.account, err)
		}
		if !strings.Contains(res.Output, tt.want) || strings.Contains(res.Output, tt.notWant) {
			t.Errorf("search_mail account %q = %q, want only %q", tt.account, res.Output, tt.want)
		}
	}
}

// An account with only SMTP must still register send_email even when the primary account has no
// SMTP host, or the operator's configured sender is silently unreachable.
func TestRegisterMailToolsRegistersSendForAnAccountOnlySender(t *testing.T) {
	emailCfg := &core.EmailConfig{
		Enabled: true, IMAPHost: "127.0.0.1",
		Accounts: map[string]core.EmailAccountConfig{"work": {SMTPHost: "127.0.0.1"}},
	}
	reg := agent.NewToolRegistry()
	registerMailTools(reg, emailCfg, nil, nil, nil)
	if reg.Get("send_email") == nil {
		t.Fatalf("send_email is not registered; tools = %v", reg.Names())
	}
}

// send_email learns the operator's own addresses from the operator profile.
func TestOperatorEmailsReadsTheOperatorProfile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "OPERATOR.toml"), []byte("[identity]\nname = \"Op\"\n\n[[identity.emails]]\naddress = \"me@example.com\"\nlabel = \"personal\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := operatorEmails(dir); len(got) != 1 || got[0].Address != "me@example.com" || got[0].Label != "personal" {
		t.Fatalf("operatorEmails = %v, want [me@example.com]", got)
	}
	if got := operatorEmails(t.TempDir()); len(got) != 0 {
		t.Fatalf("no profile gave %v, want none", got)
	}
}

// The registered send_email carries the operator's addresses: without them a send marked for the
// operator is refused, so a lost wiring would stop every "send me" email.
func TestRegisterMailToolsGivesSendEmailTheOperatorsAddresses(t *testing.T) {
	emailCfg := &core.EmailConfig{
		Enabled: true, SMTPHost: "127.0.0.1", SMTPPort: 2525, SMTPSecurity: core.MailSecurityPlain,
		FromAddress: "assistant@example.com",
	}
	reg := agent.NewToolRegistry()
	registerMailTools(reg, emailCfg, nil, nil, []core.OperatorEmail{{Address: "me@example.com", Label: "personal"}})
	send, ok := reg.Get("send_email").(*agenttools.SendEmailTool)
	if !ok {
		t.Fatalf("send_email is not registered; tools = %v", reg.Names())
	}
	if len(send.OperatorEmails) != 1 || send.OperatorEmails[0].Address != "me@example.com" {
		t.Fatalf("OperatorEmails = %v, want [me@example.com]", send.OperatorEmails)
	}
}
