package mailruntime

import (
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

func openTestKeystore(t *testing.T) *keystore.Keystore {
	t.Helper()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	return ks
}

// The refreshing source is built only when every refresh input is present. With any one
// missing, the static access token stays in use, as before this change.
func TestConfigFromCoreBuildsARefreshingSourceOnlyWhenRefreshIsConfigured(t *testing.T) {
	ks := openTestKeystore(t)
	if err := ks.Set(SecretEmailOAuth2Token, "static-access"); err != nil {
		t.Fatal(err)
	}
	base := core.EmailConfig{Username: "bot@example.com", UseOAuth2: true}

	cfg, err := ConfigFromCore(&base, ks)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TokenSource != nil || cfg.OAuth2Token != "static-access" {
		t.Fatalf("without refresh config: source=%v token=%q; want static token only", cfg.TokenSource, cfg.OAuth2Token)
	}

	if err := ks.Set(SecretEmailOAuth2RefreshToken, "rt1"); err != nil {
		t.Fatal(err)
	}
	withRefresh := base
	withRefresh.OAuth2TokenURL = "https://oauth2.googleapis.com/token"
	withRefresh.OAuth2ClientID = "cid"
	cfg, err = ConfigFromCore(&withRefresh, ks)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TokenSource == nil {
		t.Fatal("refresh token, token URL and client id are set, but no refreshing source was built")
	}

	noOAuth := withRefresh
	noOAuth.UseOAuth2 = false
	cfg, err = ConfigFromCore(&noOAuth, ks)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TokenSource != nil {
		t.Fatal("use_oauth2 is off, but a refreshing source was built")
	}
}
