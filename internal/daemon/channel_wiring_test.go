package daemon

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// TestPhaseChannels_EnabledChannelsReachTheRouter pins H4.
//
// Discord, Signal, Matrix and A2A were fully implemented and tested but CONSTRUCTED NOWHERE since
// the first commit. Config enabled them; the boot display called them "active"; the signal poller
// even STARTED, looked the adapter up, logged "signal adapter not registered, poller exiting" and
// died. Every part existed except the one line that joins them, and nothing failed loudly enough
// to notice.
//
// The router is the only thing that can carry a message, so "wired" means REGISTERED THERE.
// Asserting against config flags is what produced the original lie, and asserting the constructor
// exists proves nothing -- it always did.
func TestPhaseChannels_EnabledChannelsReachTheRouter(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "wiring.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := core.DefaultConfig()
	cfg.Channels.Signal = &core.SignalConfig{
		Enabled:   true,
		DaemonURL: "http://127.0.0.1:8080", // signal-cli JSON-RPC; without it there is nothing to talk to
	}
	// NewMatrixAdapter validates the token against the homeserver (a live whoami) before it will
	// construct -- fail-loud by design, so the test needs a real endpoint rather than a fake host.
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"user_id":"@bot:example"}`))
	}))
	defer hs.Close()
	cfg.Matrix.Enabled = true
	cfg.Matrix.HomeserverURL = hs.URL
	cfg.Matrix.AccessToken = "inline-token" // last-resort source, kept working for existing configs
	cfg.A2A.Enabled = true                  // mints its own keypair; nothing external to miss

	b := &daemonBuilder{cfg: &cfg, store: store}
	b.phaseChannels()

	for _, name := range []string{"signal", "matrix", "a2a"} {
		if b.router.GetAdapter(name) == nil {
			t.Errorf("channel %q is ENABLED in config but never reached the router: it cannot send or "+
				"receive, and the daemon used to report it 'active' anyway", name)
		}
	}
}

// TestPhaseChannels_DisabledChannelsDoNotRegister: the converse. An operator who has not enabled a
// channel must not get one, or the fix would trade a silent absence for a silent presence.
func TestPhaseChannels_DisabledChannelsDoNotRegister(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "wiring-off.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := core.DefaultConfig() // nothing enabled
	b := &daemonBuilder{cfg: &cfg, store: store}
	b.phaseChannels()

	for _, name := range []string{"discord", "slack", "signal", "matrix"} {
		if b.router.GetAdapter(name) != nil {
			t.Errorf("channel %q is NOT enabled but was registered anyway", name)
		}
	}
}

// TestPhaseChannels_EnabledButUnusableDoesNotRegister pins the fail-loud posture: a channel whose
// secret or endpoint is missing cannot work, so it must NOT be registered and pretend otherwise.
// Registering it would put a dead adapter on the router and reopen the exact "reported active,
// silently delivers nothing" hole this work closed.
func TestPhaseChannels_EnabledButUnusableDoesNotRegister(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "wiring-broken.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := core.DefaultConfig()
	cfg.Channels.Discord = &core.DiscordConfig{Enabled: true} // enabled, but no token in the keystore
	cfg.Channels.Slack = &core.SlackConfig{Enabled: true}     // enabled, but no tokens in the keystore
	cfg.Channels.Signal = &core.SignalConfig{Enabled: true}   // enabled, but no signal-cli daemon_url
	cfg.Matrix.Enabled = true                                 // enabled, but no access token anywhere

	b := &daemonBuilder{cfg: &cfg, store: store}
	b.phaseChannels()

	for _, name := range []string{"discord", "slack", "signal", "matrix"} {
		if b.router.GetAdapter(name) != nil {
			t.Errorf("channel %q is unusable (no secret/endpoint) but was registered: a dead adapter on "+
				"the router is the 'reported active, delivers nothing' failure this work removed", name)
		}
	}
}
