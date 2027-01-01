package mailruntime

import (
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

func TestConfigFromCore_UsesSharedKeystoreSecrets(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set(SecretEmailPassword, "bridge-password"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	if err := ks.Set(SecretEmailOAuth2Token, "oauth-token"); err != nil {
		t.Fatalf("set oauth token: %v", err)
	}

	cfg, err := ConfigFromCore(&core.EmailConfig{
		IMAPHost:       "127.0.0.1",
		IMAPPort:       1143,
		POP3Host:       "127.0.0.1",
		POP3Port:       1110,
		SMTPHost:       "127.0.0.1",
		SMTPPort:       1025,
		Username:       "bot@example.com",
		FromAddress:    "bot@example.com",
		AllowedSenders: []string{"operator@example.com"},
		UseOAuth2:      true,
	}, ks)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if cfg.Password != "bridge-password" || cfg.OAuth2Token != "oauth-token" {
		t.Fatalf("secrets not resolved: password=%q oauth=%q", cfg.Password, cfg.OAuth2Token)
	}
	// Mail no longer inherits the FILESYSTEM deny-on-empty policy -- it has its own,
	// and that policy fails closed. The previous assertion here required the opposite
	// and was introduced in the same commit as the discarded parameter it protected
	// (11993833, "Fix mail smoke receive proof"); it froze fail-open on the channel
	// that could reach owner authority. See TestMailWithNoConfiguredAllowlistFailsClosed.
	if !cfg.DenyOnEmpty {
		t.Fatalf("mail must fail closed on an empty allowed_senders")
	}
	if cfg.IMAPSecurity != "auto" || cfg.POP3Security != "auto" {
		t.Fatalf("security defaults = %q/%q, want auto/auto", cfg.IMAPSecurity, cfg.POP3Security)
	}
}

func TestForceReceiveProtocol(t *testing.T) {
	cfg, err := ConfigFromCore(&core.EmailConfig{
		IMAPHost: "imap.example.com",
		POP3Host: "pop.example.com",
	}, nil)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	imap, err := ForceReceiveProtocol(cfg, ProtocolIMAP)
	if err != nil {
		t.Fatalf("force imap: %v", err)
	}
	if imap.IMAPHost == "" || imap.POP3Host != "" {
		t.Fatalf("imap override = imap %q pop3 %q", imap.IMAPHost, imap.POP3Host)
	}
	pop3, err := ForceReceiveProtocol(cfg, ProtocolPOP3)
	if err != nil {
		t.Fatalf("force pop3: %v", err)
	}
	if pop3.POP3Host == "" || pop3.IMAPHost != "" {
		t.Fatalf("pop3 override = imap %q pop3 %q", pop3.IMAPHost, pop3.POP3Host)
	}
	if _, err := ForceReceiveProtocol(cfg, "smtp"); err == nil {
		t.Fatalf("unsupported protocol should fail")
	}
}

func TestConfigFromCore_DoesNotUseOAuth2TokenUnlessEnabled(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set(SecretEmailOAuth2Token, "stale-oauth-token"); err != nil {
		t.Fatalf("set oauth token: %v", err)
	}
	cfg, err := ConfigFromCore(&core.EmailConfig{}, ks)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if cfg.OAuth2Token != "" {
		t.Fatalf("unexpected oauth token without use_oauth2: %q", cfg.OAuth2Token)
	}
}

func TestConfigFromCore_ResolvesKeystoreCLIAlias(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set(core.CanonicalProviderKeystoreName(SecretEmailPassword), "bridge-password"); err != nil {
		t.Fatalf("set password alias: %v", err)
	}
	cfg, err := ConfigFromCore(&core.EmailConfig{}, ks)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if cfg.Password != "bridge-password" {
		t.Fatalf("password = %q, want alias value", cfg.Password)
	}
}

// Mail's sender policy is its OWN, not the filesystem's -- ConfigFromCore no longer
// takes a deny-on-empty argument at all -- and it fails closed.
//
// This test previously asserted the opposite ("mail should not fail closed merely
// because allowed_senders is empty"). That assertion, its sibling in
// TestConfigFromCore_UsesSharedKeystoreSecrets, and the discarded `_ bool` parameter
// they protected all arrived in one commit, 11993833 "Fix mail smoke receive proof".
// A smoke proof needing to receive from an unlisted address is a reason to configure
// the allowlist, not a reason to admit every sender on the channel that could reach
// owner authority.
func TestConfigFromCore_MailSenderPolicyIsItsOwnAndFailsClosed(t *testing.T) {
	cfg, err := ConfigFromCore(&core.EmailConfig{}, nil)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if !cfg.DenyOnEmpty {
		t.Fatalf("mail must fail closed when no allowed_senders is configured")
	}
}

// An operator who sets smtp_security must get that transport on the send path. Before this
// fix ConfigFromCore dropped the field, so DefaultConfig reset it to auto: a server that
// needs STARTTLS on port 587 got the auto rule instead, and an operator's explicit choice
// was ignored without any signal.
func TestConfigFromCore_CarriesEverySecuritySetting(t *testing.T) {
	cfg, err := ConfigFromCore(&core.EmailConfig{
		SMTPHost:     "smtp.example.com",
		SMTPPort:     587,
		SMTPSecurity: core.MailSecurityStartTLS,
		IMAPHost:     "imap.example.com",
		IMAPSecurity: core.MailSecurityStartTLS,
		POP3Host:     "pop.example.com",
		POP3Security: core.MailSecurityStartTLS,
	}, nil)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	for name, got := range map[string]string{"smtp": cfg.SMTPSecurity, "imap": cfg.IMAPSecurity, "pop3": cfg.POP3Security} {
		if got != core.MailSecurityStartTLS {
			t.Errorf("%s security = %q, want %q", name, got, core.MailSecurityStartTLS)
		}
	}
}
