package daemon

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

// The channel registrations used to be seven inline blocks in phaseChannels.
// Nothing tied a config section to its wiring, which is how discord, signal and
// matrix shipped enabled-in-config and constructed-nowhere, and how the /admit
// gate (KOP-106 (#340)) reached one channel of four. These gates hold the table to the
// two properties that fix required: every entry is complete, and every channel
// the config can express is IN the table.

// WHY: a registrar missing enabled or register would panic the daemon at boot
// (the loop calls both unconditionally), and a duplicate name would report the
// same channel twice while silently running two registrations.
func TestChannelRegistrars_EveryEntryComplete(t *testing.T) {
	seen := map[string]bool{}
	for i, reg := range channelRegistrars {
		switch {
		case strings.TrimSpace(reg.name) == "":
			t.Errorf("channelRegistrars[%d]: empty name", i)
		case reg.enabled == nil:
			t.Errorf("channelRegistrars[%d] (%s): nil enabled", i, reg.name)
		case reg.register == nil:
			t.Errorf("channelRegistrars[%d] (%s): nil register", i, reg.name)
		}
		if seen[reg.name] {
			t.Errorf("channelRegistrars: duplicate entry for %q", reg.name)
		}
		seen[reg.name] = true
	}
}

// WHY: this is the gate, not a restatement of the table. It enumerates the
// config sections a user can actually set from core.ChannelsConfig itself, so a
// new per-channel section fails the build until it is either wired or recorded
// as unwireable — the enabled-but-never-constructed defect cannot be
// reintroduced by adding a section and forgetting the daemon.
//
// Matrix and A2A live at the top level of core.Config rather than under
// [channels]; they are asserted by name because reflection over the whole config
// would sweep in every unrelated section.
func TestChannelRegistrars_CoverEveryConfigurableChannel(t *testing.T) {
	registered := map[string]bool{}
	for _, reg := range channelRegistrars {
		registered[reg.name] = true
	}

	channelsType := reflect.TypeOf(core.ChannelsConfig{})
	for i := 0; i < channelsType.NumField(); i++ {
		f := channelsType.Field(i)
		// A per-channel section is a pointer to a config struct. Scalars and
		// slices on ChannelsConfig (startup_announcements) are settings, not
		// channels.
		if f.Type.Kind() != reflect.Pointer || f.Type.Elem().Kind() != reflect.Struct {
			continue
		}
		name := strings.ToLower(f.Name)
		if !registered[name] {
			t.Errorf("core.ChannelsConfig has a [channels.%s] section with no channelRegistrars entry: "+
				"an operator can enable it and no adapter will ever be constructed. Wire it, or add an "+
				"entry whose register reports NOT wired (see voice).", name)
		}
	}

	for _, topLevel := range []string{"matrix", "a2a"} {
		if !registered[topLevel] {
			t.Errorf("top-level [%s] channel has no channelRegistrars entry", topLevel)
		}
	}
}

// WHY: the legacy [channels.voice] section is read by the status view, which
// presented it as a live channel while channel.VoiceAdapter is constructed
// nowhere in production. Reporting it as wired would be the display-not-operative
// defect this table exists to close, so the entry must stay honest.
func TestChannelRegistrars_LegacyVoiceReportsNotWired(t *testing.T) {
	b := &daemonBuilder{}
	if b.registerVoice() {
		t.Fatal("the legacy voice channel has no adapter: registerVoice must report NOT wired")
	}
}

// THE OFF SWITCH MUST SWITCH OFF. Registration used to ignore channels.telegram.enabled and key
// on keystore-token presence alone, while statusview, workspacestate, channelstate and the
// mechanic all treated the flag as the switch. An operator setting it false got a fully live
// Telegram and four status surfaces telling them it was off.
//
// A stored credential is not a request to be live: nothing here may infer enablement from a token.
func TestTelegramRegistrar_FlagIsTheAuthorityNotTheToken(t *testing.T) {
	reg := registrarNamed(t, "telegram")

	for name, tc := range map[string]struct {
		cfg  *core.TelegramConfig
		want bool
	}{
		"explicitly enabled":  {cfg: &core.TelegramConfig{Enabled: true}, want: true},
		"explicitly disabled": {cfg: &core.TelegramConfig{Enabled: false}, want: false},
		"section absent":      {cfg: nil, want: false},
	} {
		cfg := core.DefaultConfig()
		cfg.Channels.Telegram = tc.cfg
		b := &daemonBuilder{cfg: &cfg}
		if got := reg.enabled(b.cfg); got != tc.want {
			t.Errorf("%s: enabled = %v, want %v (the flag decides, never the credential)", name, got, tc.want)
		}
	}
}

// WHY: the mechanic, the status views and the daemon must agree on what "configured" means for a
// channel. They disagreed for telegram, and the disagreement's cost was a channel reported off
// while it was carrying messages. This pins them to the same predicate.
func TestTelegramRegistrar_AgreesWithTheStatusSurfaces(t *testing.T) {
	reg := registrarNamed(t, "telegram")
	for _, enabled := range []bool{true, false} {
		cfg := core.DefaultConfig()
		cfg.Channels.Telegram = &core.TelegramConfig{Enabled: enabled}
		b := &daemonBuilder{cfg: &cfg}
		// This is the predicate statusview/workspacestate/channelstate all use.
		statusSurfaceView := cfg.Channels.Telegram != nil && cfg.Channels.Telegram.Enabled
		if reg.enabled(b.cfg) != statusSurfaceView {
			t.Errorf("enabled=%v: the daemon and the status surfaces must not disagree about whether telegram is on", enabled)
		}
	}
}

func registrarNamed(t *testing.T, name string) channelRegistrar {
	t.Helper()
	for _, reg := range channelRegistrars {
		if reg.name == name {
			return reg
		}
	}
	t.Fatalf("no registrar named %q", name)
	return channelRegistrar{}
}

// WHY: before KOP-358 registerCalendar always reported "not wired". It now reports "wired" only
// when the calendar tools can actually be built. A boot report that said "calendar" while the
// client had no credentials would hide every later read and write failure behind a healthy status.
func TestRegisterCalendar_WiredOnlyWhenTheClientCanBeBuilt(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(t.TempDir(), "ks.enc"), Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("cal_pw", "s3cret"); err != nil {
		t.Fatal(err)
	}
	newCfg := func(ref string) *core.Config {
		cfg := &core.Config{}
		cfg.Channels.Calendar = &core.CalendarConfig{
			Enabled: true, CalDAVURL: "https://dav.example.com/cal/", Username: "ea", CredentialRef: ref,
			TimeZone: "Asia/Dubai", WorkingHours: "Mon-Fri 09:00-17:00", ProposedSlotCount: 3,
		}
		return cfg
	}

	b := &daemonBuilder{cfg: newCfg("cal_pw"), ks: ks}
	if !b.registerCalendar() || !b.calendarWired {
		t.Fatal("complete calendar settings must report wired")
	}

	b = &daemonBuilder{cfg: newCfg("absent"), ks: ks}
	if b.registerCalendar() || b.calendarWired {
		t.Fatal("a calendar with no password in the keystore must not report wired")
	}
}
