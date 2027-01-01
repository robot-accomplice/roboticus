// Package calendarruntime turns the [channels.calendar] settings into a CalDAV client and the
// free-time settings the calendar tools need.
//
// It is the one place that reads those settings. The daemon boot report and the tool registry both
// call it, so the channel cannot report "wired" while the tools fail to build, or the reverse.
package calendarruntime

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"roboticus/internal/calendar"
	"roboticus/internal/core"
	"roboticus/internal/freebusy"
	"roboticus/internal/keystore"
	"roboticus/internal/oauth"
)

// Settings are the principal's scheduling settings (EA-R13, EA-R14).
//
// The tools read them from here and never from model arguments. A slot cap that the model chooses
// is not a cap.
type Settings struct {
	// Location is the principal's time zone. Every time a tool reports is in it.
	Location *time.Location
	// Hours is the parsed working hours. Empty hours find no free time.
	Hours freebusy.WorkingHours
	// SlotLimit is the most slots one free-time search returns.
	SlotLimit int
}

// Runtime is the resolved calendar runtime.
type Runtime struct {
	Client   *calendar.Client
	Settings Settings
}

// FromCore builds the calendar runtime from config and the keystore.
//
// The password comes from the keystore entry that credential_ref names, never from config. With
// use_oauth2 and refresh configured (oauth2_token_url, oauth2_client_id and a refresh token in
// the keystore), the client refreshes its bearer token as it expires. With use_oauth2 alone, the
// bearer token comes from the environment variable that oauth2_token_env names, and it stops
// working when the provider expires it (about an hour for Google and Microsoft).
// A missing secret is an error and not an anonymous client: a request without credentials to a
// delegated calendar fails later with a less clear message.
func FromCore(cal *core.CalendarConfig, ks *keystore.Keystore) (Runtime, error) {
	if cal == nil {
		return Runtime{}, errors.New("channels.calendar is not configured")
	}
	settings, err := settingsFromCore(cal)
	if err != nil {
		return Runtime{}, err
	}

	cfg := calendar.Config{
		CalendarURL: strings.TrimSpace(cal.CalDAVURL),
		Identity:    strings.TrimSpace(cal.Username),
		Floating:    settings.Location,
	}
	if cal.UseOAuth2 && refreshConfigured(cal, ks) {
		cfg.TokenSource = newTokenSource("calendar", strings.TrimSpace(cal.OAuth2TokenURL), strings.TrimSpace(cal.OAuth2ClientID),
			keystoreSecret(ks, SecretCalendarOAuth2ClientSecret), keystoreSecret(ks, SecretCalendarOAuth2RefreshToken),
			func(rt string) error { return ks.Set(SecretCalendarOAuth2RefreshToken, rt) })
	} else if cal.UseOAuth2 {
		name := strings.TrimSpace(cal.OAuth2TokenEnv)
		cfg.BearerToken = strings.TrimSpace(os.Getenv(name))
		if cfg.BearerToken == "" {
			return Runtime{}, fmt.Errorf("channels.calendar.use_oauth2 is set but the environment variable %q holds no token", name)
		}
	} else {
		cfg.Username = strings.TrimSpace(cal.Username)
		cfg.Password = keystoreSecret(ks, strings.TrimSpace(cal.CredentialRef))
		if cfg.Username == "" || cfg.Password == "" {
			return Runtime{}, errors.New("channels.calendar needs a username and a password in the keystore entry that credential_ref names")
		}
	}

	client, err := calendar.NewClient(cfg)
	if err != nil {
		return Runtime{}, err
	}
	return Runtime{Client: client, Settings: settings}, nil
}

func settingsFromCore(cal *core.CalendarConfig) (Settings, error) {
	loc := time.Local
	if name := strings.TrimSpace(cal.TimeZone); name != "" {
		parsed, err := time.LoadLocation(name)
		if err != nil {
			return Settings{}, fmt.Errorf("channels.calendar.time_zone %q: %w", name, err)
		}
		loc = parsed
	}
	hours, err := freebusy.ParseWorkingHours(cal.WorkingHours)
	if err != nil {
		return Settings{}, fmt.Errorf("channels.calendar.working_hours: %w", err)
	}
	if cal.ProposedSlotCount < 0 {
		return Settings{}, fmt.Errorf("channels.calendar.proposed_slot_count %d is negative", cal.ProposedSlotCount)
	}
	return Settings{Location: loc, Hours: hours, SlotLimit: cal.ProposedSlotCount}, nil
}

// Keystore entries for a refreshing calendar OAuth2 token. They are separate from the mail
// entries: a provider that rotates refresh tokens retires the old one, so two channels that
// shared one entry would leave one of them holding a dead token.
const (
	SecretCalendarOAuth2RefreshToken = "calendar_oauth2_refresh_token"
	SecretCalendarOAuth2ClientSecret = "calendar_oauth2_client_secret"
)

// newTokenSource is a seam for tests: the real refresher only reaches public hosts.
var newTokenSource = oauth.NewRefreshingTokenSource

func refreshConfigured(cal *core.CalendarConfig, ks *keystore.Keystore) bool {
	return strings.TrimSpace(cal.OAuth2TokenURL) != "" && strings.TrimSpace(cal.OAuth2ClientID) != "" &&
		keystoreSecret(ks, SecretCalendarOAuth2RefreshToken) != ""
}

func keystoreSecret(ks *keystore.Keystore, name string) string {
	if ks == nil || name == "" || !ks.IsUnlocked() {
		return ""
	}
	return ks.GetOrEmpty(name)
}
