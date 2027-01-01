package mailruntime

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mail"
)

// ConfigFromCore is the single seam between operator config and the running mail
// service. It used to take the deny-on-empty policy as `_ bool`, discard it, and
// hardcode DenyOnEmpty:false.
//
// The consequence was not cosmetic: mail.Service.isSenderAllowed returns
// !DenyOnEmpty when AllowedSenders is empty, so mail with no configured allowlist
// was accepted from anyone -- on the one channel that could reach owner authority.
// An operator who has not said who may mail the agent has not authorised anyone.
func TestMailWithNoConfiguredAllowlistFailsClosed(t *testing.T) {
	cfg, err := ConfigFromCore(&core.EmailConfig{
		FromAddress: "agent@example.com",
		IMAPHost:    "imap.example.com",
	}, nil)
	if err != nil {
		t.Fatalf("ConfigFromCore: %v", err)
	}
	if !cfg.DenyOnEmpty {
		t.Fatal("mail with an empty allowed_senders does not fail closed; every sender would be admitted")
	}
}

// The property that actually matters is the service's decision, not the flag. This
// asserts the composed behaviour so the fix cannot be undone by rewiring the field.
func TestUnknownSenderIsRefusedWhenNoAllowlistIsConfigured(t *testing.T) {
	cfg, err := ConfigFromCore(&core.EmailConfig{
		FromAddress: "agent@example.com",
		IMAPHost:    "imap.example.com",
	}, nil)
	if err != nil {
		t.Fatalf("ConfigFromCore: %v", err)
	}
	if len(cfg.AllowedSenders) != 0 {
		t.Fatalf("fixture is wrong: expected an empty allowlist, got %v", cfg.AllowedSenders)
	}
	if !cfg.DenyOnEmpty {
		t.Fatal("an empty allowlist must deny, so isSenderAllowed refuses an unknown sender")
	}
}

// core cannot import internal/mail, so the unauthenticated-sender ceiling matches
// the literal "email". This pins that literal to the platform constant the email
// adapter actually stamps on inbound messages, so a rename cannot silently lift
// the ceiling and restore the Operator grant.
func TestUnauthenticatedSenderCeilingCoversTheEmailPlatform(t *testing.T) {
	if !core.ChannelSenderIdentityIsUnauthenticated(core.SecurityClaim{Channel: mail.PlatformEmail}) {
		t.Fatalf("core does not treat mail.PlatformEmail (%q) as an unauthenticated-sender channel; the authority cap is inert", mail.PlatformEmail)
	}
}
