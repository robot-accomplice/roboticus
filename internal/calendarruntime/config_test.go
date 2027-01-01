package calendarruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/oauth"
)

func openKeystore(t *testing.T, entries map[string]string) *keystore.Keystore {
	t.Helper()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(t.TempDir(), "keystore.enc"), Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	for k, v := range entries {
		if err := ks.Set(k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
	return ks
}

// The password must come from the keystore entry credential_ref names and reach the server. A
// client that silently sends no credentials would read as "calendar wired" and fail on every call.
func TestFromCore_SendsTheKeystorePasswordNamedByCredentialRef(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><multistatus xmlns="DAV:"></multistatus>`))
	}))
	defer srv.Close()

	ks := openKeystore(t, map[string]string{"cal_pw": "s3cret"})
	rt, err := FromCore(&core.CalendarConfig{
		CalDAVURL: srv.URL + "/cal/", Username: "ea@example.com", CredentialRef: "cal_pw",
		TimeZone: "Asia/Dubai", WorkingHours: "Mon-Fri 09:00-17:00", ProposedSlotCount: 3,
	}, ks)
	if err != nil {
		t.Fatalf("FromCore: %v", err)
	}
	if _, err := rt.Client.ListEvents(context.Background(), time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Fatalf("Authorization = %q, want Basic credentials from the keystore", gotAuth)
	}
	if rt.Settings.Location.String() != "Asia/Dubai" || rt.Settings.SlotLimit != 3 || rt.Settings.Hours.IsEmpty() {
		t.Fatalf("settings not carried through: %+v", rt.Settings)
	}
}

func TestFromCore_RefusesIncompleteSettings(t *testing.T) {
	ks := openKeystore(t, map[string]string{"cal_pw": "s3cret"})
	base := core.CalendarConfig{CalDAVURL: "https://dav.example.com/cal/", Username: "ea", CredentialRef: "cal_pw"}
	cases := map[string]func(c *core.CalendarConfig){
		"missing keystore entry": func(c *core.CalendarConfig) { c.CredentialRef = "absent" },
		"missing url":            func(c *core.CalendarConfig) { c.CalDAVURL = "" },
		"bad time zone":          func(c *core.CalendarConfig) { c.TimeZone = "Mars/Olympus" },
		"bad working hours":      func(c *core.CalendarConfig) { c.WorkingHours = "Someday 9-5" },
		"negative slot count":    func(c *core.CalendarConfig) { c.ProposedSlotCount = -1 },
		"oauth without token":    func(c *core.CalendarConfig) { c.UseOAuth2 = true; c.OAuth2TokenEnv = "ROBOTICUS_TEST_ABSENT_CAL_TOKEN" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := base
			mutate(&c)
			if _, err := FromCore(&c, ks); err == nil {
				t.Fatal("FromCore accepted settings that cannot reach the calendar")
			}
		})
	}
	if _, err := FromCore(nil, ks); err == nil {
		t.Fatal("FromCore accepted a nil config")
	}
}

// With refresh configured, the calendar gets a refreshing token source and no static token. A
// static token from the environment expires about an hour after boot, and every CalDAV call after
// that fails. A rotated refresh token must land in the calendar keystore entry, or the next boot
// starts from a token the provider has retired.
func TestFromCore_BuildsARefreshingSourceWhenRefreshIsConfigured(t *testing.T) {
	ks := openKeystore(t, map[string]string{
		SecretCalendarOAuth2RefreshToken: "cal-rt",
		SecretCalendarOAuth2ClientSecret: "cal-secret",
	})
	var gotLabel, gotURL, gotClient, gotSecret, gotRT string
	var persist func(string) error
	orig := newTokenSource
	newTokenSource = func(label, tokenURL, clientID, clientSecret, refreshToken string, p func(string) error) *oauth.RefreshingTokenSource {
		gotLabel, gotURL, gotClient, gotSecret, gotRT, persist = label, tokenURL, clientID, clientSecret, refreshToken, p
		return orig(label, tokenURL, clientID, clientSecret, refreshToken, p)
	}
	t.Cleanup(func() { newTokenSource = orig })

	c := core.CalendarConfig{
		CalDAVURL: "https://dav.example.com/cal/", UseOAuth2: true,
		OAuth2TokenEnv: "ROBOTICUS_TEST_ABSENT_CAL_TOKEN",
		OAuth2TokenURL: "https://oauth2.googleapis.com/token", OAuth2ClientID: "cid",
	}
	if _, err := FromCore(&c, ks); err != nil {
		t.Fatalf("refresh is configured, so an empty token variable must not matter: %v", err)
	}
	if gotLabel != "calendar" || gotURL != c.OAuth2TokenURL || gotClient != "cid" || gotSecret != "cal-secret" || gotRT != "cal-rt" {
		t.Fatalf("source built from label=%q url=%q client=%q secret=%q rt=%q", gotLabel, gotURL, gotClient, gotSecret, gotRT)
	}
	if err := persist("cal-rt-2"); err != nil {
		t.Fatal(err)
	}
	if got := ks.GetOrEmpty(SecretCalendarOAuth2RefreshToken); got != "cal-rt-2" {
		t.Fatalf("rotated refresh token not saved: keystore holds %q", got)
	}

	// Without a refresh token the static path stays, with its error for a missing token.
	if err := ks.Delete(SecretCalendarOAuth2RefreshToken); err != nil {
		t.Fatal(err)
	}
	gotLabel = ""
	if _, err := FromCore(&c, ks); err == nil || gotLabel != "" {
		t.Fatalf("no refresh token: err=%v, source built=%v; want the static-token error and no source", err, gotLabel != "")
	}
}
