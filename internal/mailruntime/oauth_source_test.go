package mailruntime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kopos/internal/core"
	"kopos/internal/oauth"
)

type fakeRefresher struct {
	calls []string // refresh tokens presented, in order
	next  []*oauth.OAuthToken
	err   error
}

func (f *fakeRefresher) refresh(_ context.Context, refreshToken string) (*oauth.OAuthToken, error) {
	f.calls = append(f.calls, refreshToken)
	if f.err != nil {
		return nil, f.err
	}
	tok := f.next[0]
	if len(f.next) > 1 {
		f.next = f.next[1:]
	}
	return tok, nil
}

func newTestSource(f *fakeRefresher, now *time.Time, persist func(string) error) *RefreshingTokenSource {
	if persist == nil {
		persist = func(string) error { return nil }
	}
	return &RefreshingTokenSource{
		refresh:      f.refresh,
		persist:      persist,
		refreshToken: "rt1",
		now:          func() time.Time { return *now },
	}
}

// A mailbox access token lives about an hour. The poll runs every 30 s, so the source must
// reuse a live token rather than hit the token endpoint on every poll.
func TestRefreshingTokenSourceReusesALiveTokenAndRefreshesNearExpiry(t *testing.T) {
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	f := &fakeRefresher{next: []*oauth.OAuthToken{
		{AccessToken: "a1", ExpiresAt: now.Add(time.Hour)},
		{AccessToken: "a2", ExpiresAt: now.Add(2 * time.Hour)},
	}}
	src := newTestSource(f, &now, nil)

	for range 3 {
		got, err := src.Token(context.Background())
		if err != nil || got != "a1" {
			t.Fatalf("Token = %q, %v; want a1", got, err)
		}
	}
	if len(f.calls) != 1 {
		t.Fatalf("refreshed %d times for a live token, want 1", len(f.calls))
	}

	// Inside the skew window the token may expire mid-session (IMAP poll, SMTP DATA), so the
	// source refreshes before it is presented.
	now = now.Add(time.Hour - tokenExpirySkew + time.Second)
	got, err := src.Token(context.Background())
	if err != nil || got != "a2" {
		t.Fatalf("Token near expiry = %q, %v; want a2", got, err)
	}
}

// Microsoft rotates the refresh token. The new one must be used next time AND written to the
// keystore, or a restart presents a token the provider may have retired.
func TestRefreshingTokenSourcePersistsARotatedRefreshToken(t *testing.T) {
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	f := &fakeRefresher{next: []*oauth.OAuthToken{
		{AccessToken: "a1", RefreshToken: "rt2", ExpiresAt: now.Add(time.Hour)},
		{AccessToken: "a2", ExpiresAt: now.Add(2 * time.Hour)},
	}}
	var persisted []string
	src := newTestSource(f, &now, func(rt string) error { persisted = append(persisted, rt); return nil })

	if _, err := src.Token(context.Background()); err != nil {
		t.Fatalf("Token: %v", err)
	}
	src.Invalidate()
	if _, err := src.Token(context.Background()); err != nil {
		t.Fatalf("Token after invalidate: %v", err)
	}
	if strings.Join(f.calls, ",") != "rt1,rt2" {
		t.Fatalf("refresh tokens presented = %v, want rt1 then the rotated rt2", f.calls)
	}
	if strings.Join(persisted, ",") != "rt2" {
		t.Fatalf("persisted = %v, want only the rotated rt2", persisted)
	}
}

// A keystore write failure must not stop mail: the in-memory token still works this run.
func TestRefreshingTokenSourceKeepsWorkingWhenPersistFails(t *testing.T) {
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	f := &fakeRefresher{next: []*oauth.OAuthToken{{AccessToken: "a1", RefreshToken: "rt2", ExpiresAt: now.Add(time.Hour)}}}
	src := newTestSource(f, &now, func(string) error { return errors.New("keystore locked") })

	got, err := src.Token(context.Background())
	if err != nil || got != "a1" {
		t.Fatalf("Token = %q, %v; want a1 despite the persist failure", got, err)
	}
}

// A revoked token fails at AUTHENTICATE long before its expiry. Invalidate must force the
// next call to refresh, or the mailbox stays locked out until the old expiry passes.
func TestRefreshingTokenSourceRefreshesAfterInvalidate(t *testing.T) {
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	f := &fakeRefresher{next: []*oauth.OAuthToken{
		{AccessToken: "a1", ExpiresAt: now.Add(time.Hour)},
		{AccessToken: "a2", ExpiresAt: now.Add(time.Hour)},
	}}
	src := newTestSource(f, &now, nil)
	_, _ = src.Token(context.Background())
	src.Invalidate()
	got, err := src.Token(context.Background())
	if err != nil || got != "a2" {
		t.Fatalf("Token after invalidate = %q, %v; want a2", got, err)
	}
}

func TestRefreshingTokenSourceSurfacesARefreshFailure(t *testing.T) {
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	f := &fakeRefresher{err: errors.New("refresh failed (400): invalid_grant")}
	src := newTestSource(f, &now, nil)
	_, err := src.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("Token error = %v, want the provider's invalid_grant", err)
	}
}

func openTestKeystore(t *testing.T) *core.Keystore {
	t.Helper()
	ks, err := core.OpenKeystore(core.KeystoreConfig{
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
