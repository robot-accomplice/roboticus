package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestConfiguredAccessFromConfig_DefaultHasNoCalendarOrEmailAccess(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Email = nil

	summary := ConfiguredAccessFromConfig(&cfg).SummaryFor("What access do you currently have to my calendar and email?")
	for _, want := range []string{
		"calendar: configured=false",
		"email: configured=false",
		"read=not_configured",
		"write=not_configured",
		"no calendar runtime config section is present",
		"channels.email is not configured",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "authenticated") {
		t.Fatalf("summary must not claim authenticated access without proof:\n%s", summary)
	}
}

func TestConfiguredAccessFromConfig_EmailConfiguredKeepsAuthUnverified(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Email = &core.EmailConfig{
		Enabled:     true,
		IMAPHost:    "127.0.0.1",
		IMAPPort:    1143,
		SMTPHost:    "127.0.0.1",
		SMTPPort:    1025,
		Username:    "jon@example.com",
		FromAddress: "jon@example.com",
	}

	summary := ConfiguredAccessFromConfig(&cfg).SummaryFor("can you read and send email?")
	for _, want := range []string{
		"email: configured=true, enabled=true",
		"read=configured_auth_unverified",
		"write=configured_auth_unverified",
		"credential_proof=username_configured_secret_unverified",
		"imap endpoint configured at 127.0.0.1:1143",
		"smtp endpoint configured at 127.0.0.1:1025",
		"local mail endpoint detected",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
}

func TestConfiguredAccessFromConfig_EmailSupportsPOP3Evidence(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Email = &core.EmailConfig{
		Enabled:  true,
		POP3Host: "mail.example.com",
		POP3Port: 995,
		Username: "jon@example.com",
	}

	summary := ConfiguredAccessFromConfig(&cfg).SummaryFor("is POP3 mail connected?")
	if !strings.Contains(summary, "pop3 endpoint configured at mail.example.com:995") {
		t.Fatalf("summary missing POP3 endpoint evidence:\n%s", summary)
	}
	if !strings.Contains(summary, "read=configured_auth_unverified") {
		t.Fatalf("POP3 receive path should be configured but auth-unverified:\n%s", summary)
	}
}

func TestConfiguredAccessSummaryIgnoresNonAccessQuestions(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Email = &core.EmailConfig{Enabled: true, IMAPHost: "localhost", Username: "jon"}

	if got := ConfiguredAccessFromConfig(&cfg).SummaryFor("what can your subagents do?"); got != "" {
		t.Fatalf("non-access query should not produce configured-access summary, got:\n%s", got)
	}
}
