package updatecmd

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/calendarruntime"
	"roboticus/internal/keystore"
	"roboticus/internal/mailruntime"
	"roboticus/internal/oauth"
	"roboticus/internal/testutil"
)

func TestServiceOAuthLogin_GoogleCombinedStoresMailAndCalendarSecrets(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-master-kop387")

	preset, ok := lookupServiceOAuthPreset("google")
	if !ok {
		t.Fatal("expected google preset to exist")
	}

	var gotCfg oauth.OAuthPKCEConfig
	fakeFlow := func(_ context.Context, cfg oauth.OAuthPKCEConfig) (*oauth.OAuthToken, error) {
		gotCfg = cfg
		return &oauth.OAuthToken{
			AccessToken:  "ya29.access",
			RefreshToken: "1//refresh-token-value",
		}, nil
	}

	var out bytes.Buffer
	err := runServiceOAuthLogin(
		context.Background(),
		preset,
		"google-client-id.apps.googleusercontent.com",
		18788,
		"",
		func() (string, error) { return "GOCSPX-secret-value", nil },
		&out,
		fakeFlow,
	)
	if err != nil {
		t.Fatalf("runServiceOAuthLogin: %v", err)
	}

	if gotCfg.ClientSecret != "GOCSPX-secret-value" {
		t.Errorf("ClientSecret = %q, want GOCSPX-secret-value", gotCfg.ClientSecret)
	}
	if gotCfg.ExtraAuthParams["access_type"] != "offline" || gotCfg.ExtraAuthParams["prompt"] != "consent" {
		t.Errorf("ExtraAuthParams = %+v, want access_type=offline and prompt=consent", gotCfg.ExtraAuthParams)
	}
	if strings.Contains(out.String(), "GOCSPX-secret-value") || strings.Contains(out.String(), "refresh-token-value") {
		t.Errorf("output must never echo secrets: %q", out.String())
	}

	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(home, ".roboticus", "keystore.enc"),
		Passphrase: "test-master-kop387",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	for _, want := range [][2]string{
		{mailruntime.SecretEmailOAuth2RefreshToken, "1//refresh-token-value"},
		{mailruntime.SecretEmailOAuth2ClientSecret, "GOCSPX-secret-value"},
		{calendarruntime.SecretCalendarOAuth2RefreshToken, "1//refresh-token-value"},
		{calendarruntime.SecretCalendarOAuth2ClientSecret, "GOCSPX-secret-value"},
	} {
		if got := ks.GetOrEmpty(want[0]); got != want[1] {
			t.Errorf("keystore[%q] = %q, want %q", want[0], got, want[1])
		}
	}
}

func TestResolveServiceOAuthSecretNames_NamedAccount(t *testing.T) {
	preset, _ := lookupServiceOAuthPreset("google-mail")
	names := resolveServiceOAuthSecretNames(preset, "work")
	if names.emailRefresh != "email_work_oauth2_refresh_token" || names.emailSecret != "email_work_oauth2_client_secret" {
		t.Fatalf("unexpected named account secret names: %+v", names)
	}
	if names.calendarRefresh != "" || names.calendarSecret != "" {
		t.Fatalf("google-mail should not populate calendar secrets: %+v", names)
	}
}
