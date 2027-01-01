package mailruntime

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/oauth"
)

// Each account has its own credentials. If the work account fell back to the primary
// password, the engine would log in to the work server with another mailbox's secret;
// if a rotated work refresh token overwrote the primary one, the primary mailbox would
// stop working at its next refresh.
func TestAccountConfigFromCoreUsesTheAccountsOwnSecrets(t *testing.T) {
	ks := openTestKeystore(t)
	for k, v := range map[string]string{
		SecretEmailPassword:               "primary-pw",
		SecretEmailOAuth2RefreshToken:     "primary-rt",
		"email_work_password":             "work-pw",
		"email_work_oauth2_refresh_token": "work-rt",
	} {
		if err := ks.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	var builtFrom string
	var persist func(string) error
	orig := newTokenSource
	newTokenSource = func(label, tokenURL, clientID, clientSecret, refreshToken string, p func(string) error) *oauth.RefreshingTokenSource {
		builtFrom, persist = refreshToken, p
		return orig(label, tokenURL, clientID, clientSecret, refreshToken, p)
	}
	t.Cleanup(func() { newTokenSource = orig })
	acct := core.EmailAccountConfig{IMAPHost: "imap.work.example", Username: "bot@work.example",
		UseOAuth2: true, OAuth2TokenURL: "https://oauth2.example/token", OAuth2ClientID: "cid"}

	cfg, err := AccountConfigFromCore("work", acct, ks)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Password != "work-pw" || cfg.IMAPHost != "imap.work.example" {
		t.Errorf("password=%q host=%q, want the work account's own values", cfg.Password, cfg.IMAPHost)
	}
	if cfg.TokenSource == nil || builtFrom != "work-rt" {
		t.Fatalf("token source built from %q, want the work refresh token", builtFrom)
	}
	if err := persist("work-rt-2"); err != nil {
		t.Fatal(err)
	}
	if got := ks.GetOrEmpty("email_work_oauth2_refresh_token"); got != "work-rt-2" {
		t.Errorf("work refresh token = %q, want the rotated one", got)
	}
	if got := ks.GetOrEmpty(SecretEmailOAuth2RefreshToken); got != "primary-rt" {
		t.Errorf("primary refresh token = %q: a work rotation overwrote the primary mailbox's token", got)
	}
}

// An account with no password of its own must not log in with the primary password.
func TestAccountConfigFromCoreDoesNotBorrowThePrimaryPassword(t *testing.T) {
	ks := openTestKeystore(t)
	if err := ks.Set(SecretEmailPassword, "primary-pw"); err != nil {
		t.Fatal(err)
	}
	cfg, err := AccountConfigFromCore("work", core.EmailAccountConfig{IMAPHost: "imap.work.example"}, ks)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Password != "" {
		t.Errorf("password = %q, want empty: the work account borrowed the primary secret", cfg.Password)
	}
}
