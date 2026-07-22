package daemon

import (
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The channel registrations used to be seven inline blocks in phaseChannels.
// Nothing tied a config section to its wiring, which is how discord, signal and
// matrix shipped enabled-in-config and constructed-nowhere, and how the /admit
// gate (#340) reached one channel of four. These gates hold the table to the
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
		if f.Type.Kind() != reflect.Ptr || f.Type.Elem().Kind() != reflect.Struct {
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
