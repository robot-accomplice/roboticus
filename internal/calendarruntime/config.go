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

	"kopos/internal/calendar"
	"kopos/internal/core"
	"kopos/internal/freebusy"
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
// use_oauth2, the bearer token comes from the environment variable that oauth2_token_env names.
// A missing secret is an error and not an anonymous client: a request without credentials to a
// delegated calendar fails later with a less clear message.
func FromCore(cal *core.CalendarConfig, ks *core.Keystore) (Runtime, error) {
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
	if cal.UseOAuth2 {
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

func keystoreSecret(ks *core.Keystore, name string) string {
	if ks == nil || name == "" || !ks.IsUnlocked() {
		return ""
	}
	return ks.GetOrEmpty(name)
}
