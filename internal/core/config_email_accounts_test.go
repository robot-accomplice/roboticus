package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An account name becomes part of keystore key names (email_<name>_password) and the
// value of a tool argument. A name with a space, an upper-case letter or a dot would
// make a key the operator cannot type the same way twice, so validation refuses it at
// load time, not at the first send. "default" is the primary account's name in the
// tool argument, so a second account with that name would shadow it.
func TestConfig_Validate_EmailAccountNames(t *testing.T) {
	tests := []struct {
		name        string
		account     string
		errContains string
	}{
		{name: "lower-case name", account: "work", errContains: ""},
		{name: "digits, dash and underscore", account: "ops-2_eu", errContains: ""},
		{name: "upper case", account: "Work", errContains: `channels.email.accounts name "Work"`},
		{name: "space", account: "my work", errContains: `channels.email.accounts name "my work"`},
		{name: "dot", account: "a.b", errContains: `channels.email.accounts name "a.b"`},
		{name: "leading dash", account: "-x", errContains: `channels.email.accounts name "-x"`},
		{name: "too long", account: strings.Repeat("a", 33), errContains: "channels.email.accounts name"},
		{name: "reserved default", account: "default", errContains: `"default" is reserved`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Channels.Email = &EmailConfig{Enabled: true, Accounts: map[string]EmailAccountConfig{
				tt.account: {IMAPHost: "imap.example.com"},
			}}
			err := cfg.Validate()
			if tt.errContains == "" {
				if err != nil {
					t.Fatalf("expected valid config, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.errContains) {
				t.Fatalf("error = %v, want one containing %q", err, tt.errContains)
			}
		})
	}
}

// A second account gets the same transport check as the primary one. Without it, a typo
// such as "ssl" reaches the dialer and fails at the first tool call, far from the config.
func TestConfig_Validate_EmailAccountSecurity(t *testing.T) {
	for _, tt := range []struct {
		acct EmailAccountConfig
		key  string
	}{
		{EmailAccountConfig{IMAPSecurity: "ssl"}, "channels.email.accounts.work.imap_security"},
		{EmailAccountConfig{SMTPSecurity: "ssl"}, "channels.email.accounts.work.smtp_security"},
		{EmailAccountConfig{POP3Security: "ssl"}, "channels.email.accounts.work.pop3_security"},
	} {
		cfg := DefaultConfig()
		cfg.Channels.Email = &EmailConfig{Enabled: true, Accounts: map[string]EmailAccountConfig{"work": tt.acct}}
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), tt.key) {
			t.Errorf("error = %v, want one naming %s", err, tt.key)
		}
	}
}

// The operator writes accounts as [channels.email.accounts.<name>] tables. This proves the
// TOML tags decode into the map, so a tag typo cannot silently drop an account.
func TestLoadConfig_DecodesEmailAccountTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	const doc = `
[channels.email]
enabled = true
imap_host = "imap.primary.example"

[channels.email.accounts.work]
imap_host = "imap.work.example"
smtp_host = "smtp.work.example"
username = "bot@work.example"
from_address = "bot@work.example"
use_oauth2 = true
oauth2_token_url = "https://oauth2.googleapis.com/token"
oauth2_client_id = "cid"
`
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("LoadConfigFromFile: %v", err)
	}
	got, ok := cfg.Channels.Email.Accounts["work"]
	if !ok {
		t.Fatalf("accounts = %+v, want a \"work\" account", cfg.Channels.Email.Accounts)
	}
	want := EmailAccountConfig{
		IMAPHost: "imap.work.example", SMTPHost: "smtp.work.example",
		Username: "bot@work.example", FromAddress: "bot@work.example",
		UseOAuth2: true, OAuth2TokenURL: "https://oauth2.googleapis.com/token", OAuth2ClientID: "cid",
	}
	if got != want {
		t.Errorf("work account = %+v\nwant           %+v", got, want)
	}
}
