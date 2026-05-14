package mailruntime

import (
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

func TestConfigFromCore_UsesSharedKeystoreSecrets(t *testing.T) {
	ks, err := core.OpenKeystore(core.KeystoreConfig{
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
	}, true, ks)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if cfg.Password != "bridge-password" || cfg.OAuth2Token != "oauth-token" {
		t.Fatalf("secrets not resolved: password=%q oauth=%q", cfg.Password, cfg.OAuth2Token)
	}
	if cfg.DenyOnEmpty {
		t.Fatalf("mail must not inherit filesystem deny-on-empty policy")
	}
	if cfg.IMAPSecurity != "auto" || cfg.POP3Security != "auto" {
		t.Fatalf("security defaults = %q/%q, want auto/auto", cfg.IMAPSecurity, cfg.POP3Security)
	}
}

func TestForceReceiveProtocol(t *testing.T) {
	cfg, err := ConfigFromCore(&core.EmailConfig{
		IMAPHost: "imap.example.com",
		POP3Host: "pop.example.com",
	}, true, nil)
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
	ks, err := core.OpenKeystore(core.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set(SecretEmailOAuth2Token, "stale-oauth-token"); err != nil {
		t.Fatalf("set oauth token: %v", err)
	}
	cfg, err := ConfigFromCore(&core.EmailConfig{}, true, ks)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if cfg.OAuth2Token != "" {
		t.Fatalf("unexpected oauth token without use_oauth2: %q", cfg.OAuth2Token)
	}
}

func TestConfigFromCore_ResolvesKeystoreCLIAlias(t *testing.T) {
	ks, err := core.OpenKeystore(core.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set(core.CanonicalProviderKeystoreName(SecretEmailPassword), "bridge-password"); err != nil {
		t.Fatalf("set password alias: %v", err)
	}
	cfg, err := ConfigFromCore(&core.EmailConfig{}, true, ks)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if cfg.Password != "bridge-password" {
		t.Fatalf("password = %q, want alias value", cfg.Password)
	}
}

func TestConfigFromCore_EmptyMailAllowlistDoesNotInheritFilesystemDeny(t *testing.T) {
	cfg, err := ConfigFromCore(&core.EmailConfig{}, false, nil)
	if err != nil {
		t.Fatalf("config from core: %v", err)
	}
	if cfg.DenyOnEmpty {
		t.Fatalf("mail should not fail closed merely because allowed_senders is empty")
	}
}
