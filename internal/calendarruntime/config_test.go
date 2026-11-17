package calendarruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kopos/internal/core"
)

func openKeystore(t *testing.T, entries map[string]string) *core.Keystore {
	t.Helper()
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: filepath.Join(t.TempDir(), "keystore.enc"), Passphrase: "test-pass"})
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
		"oauth without token":    func(c *core.CalendarConfig) { c.UseOAuth2 = true; c.OAuth2TokenEnv = "KOPOS_TEST_ABSENT_CAL_TOKEN" },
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
