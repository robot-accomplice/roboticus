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
		"channels.calendar is not configured",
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

// A configured CalDAV collection reports read and write access, because one URL serves
// both directions. Auth stays unverified: nothing here proved the credential works.
func TestConfiguredAccessFromConfig_CalendarConfiguredKeepsAuthUnverified(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Calendar = &core.CalendarConfig{
		Enabled:       true,
		CalDAVURL:     "https://caldav.example.com/calendars/assistant/work/",
		Username:      "assistant@example.com",
		CredentialRef: "calendar.account_credential",
		TimeZone:      "Asia/Dubai",
	}

	summary := ConfiguredAccessFromConfig(&cfg).SummaryFor("what access do you have to my calendar?")
	for _, want := range []string{
		"calendar: configured=true, enabled=true",
		"read=configured_auth_unverified",
		"write=configured_auth_unverified",
		"reachability=enabled_auth_unverified",
		"credential_proof=credential_reference_configured_auth_unverified",
		"caldav endpoint configured at https://caldav.example.com",
		"time zone is Asia/Dubai",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "authenticated") {
		t.Fatalf("summary must not claim authenticated access without proof:\n%s", summary)
	}
}

// A calendar section with no URL must not report access. A username alone reaches no
// server, and the model must not answer that it can read the calendar.
func TestConfiguredAccessFromConfig_CalendarWithoutURLHasNoAccess(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Calendar = &core.CalendarConfig{
		Enabled:  true,
		Username: "assistant@example.com",
	}

	summary := ConfiguredAccessFromConfig(&cfg).SummaryFor("can you read my calendar?")
	for _, want := range []string{
		"read=not_configured",
		"write=not_configured",
		"reachability=not_configured",
		"caldav endpoint is missing",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
}

// The evidence string reaches the model prompt. A CalDAV URL can carry userinfo and a
// path that names the principal. Neither may leave the config.
func TestConfiguredAccessFromConfig_CalendarURLCredentialsNeverReachThePrompt(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Calendar = &core.CalendarConfig{
		Enabled:   true,
		CalDAVURL: "https://assistant:hunter2@caldav.example.com/calendars/zack/private/",
		Username:  "assistant@example.com",
	}

	summary := ConfiguredAccessFromConfig(&cfg).SummaryFor("what calendar access do you have?")
	for _, leaked := range []string{"hunter2", "assistant:hunter2", "/calendars/", "zack"} {
		if strings.Contains(summary, leaked) {
			t.Fatalf("summary leaks %q:\n%s", leaked, summary)
		}
	}
	if !strings.Contains(summary, "caldav endpoint configured at https://caldav.example.com") {
		t.Fatalf("summary missing the host-only endpoint:\n%s", summary)
	}
}
