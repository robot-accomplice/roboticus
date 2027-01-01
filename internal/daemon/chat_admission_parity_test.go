package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// allChannelsBuilder brings up phaseChannels with every scope-gated channel enabled, so the gate
// below sees the real registration path rather than a list of channels someone remembered.
func allChannelsBuilder(t *testing.T) *daemonBuilder {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "admit.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Tokens come from the keystore, never config or env, so telegram and discord need one here or
	// they never register and the gate would silently cover only half the adapters.
	ks := newTestKeystore(t)
	for _, kv := range [][2]string{
		{channel.DefaultTelegramTokenKeystoreName, "test-telegram-token"},
		{channel.DefaultDiscordTokenKeystoreName, "test-discord-token"},
	} {
		if err := ks.Set(kv[0], kv[1]); err != nil {
			t.Fatalf("seed keystore %s: %v", kv[0], err)
		}
	}

	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}
	cfg.Channels.Discord = &core.DiscordConfig{Enabled: true}
	cfg.Channels.Signal = &core.SignalConfig{Enabled: true, DaemonURL: "http://127.0.0.1:8080"}
	// NewMatrixAdapter validates its token against the homeserver before it will construct
	// (fail-loud by design), so this needs a real endpoint rather than a fake host.
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"user_id":"@bot:example"}`))
	}))
	t.Cleanup(hs.Close)
	cfg.Matrix.Enabled = true
	cfg.Matrix.HomeserverURL = hs.URL
	cfg.Matrix.AccessToken = "inline-token"

	b := &daemonBuilder{cfg: &cfg, store: store, ks: ks}
	b.phaseChannels()
	return b
}

// THE PARITY GATE (KOP-106 (#340)). Every registered adapter that CAN take a live admission checker must have
// one after boot, and it must be scoped to its OWN channel.
//
// F18 shipped for Telegram alone: the checker was set inline in the Telegram registration block, and
// Discord, Signal and Matrix -- registered in the same function immediately after -- received only
// their static config allowlists. An operator on those channels had to hand-edit config and restart,
// which is exactly the workflow F18 was built to eliminate. Nothing about the backing store was
// Telegram-specific: RBACRepository.IsChatAdmitted has always taken a channel name.
//
// It was easy to miss on three of four branches because the registration blocks share no helper
// despite near-identical shapes: a per-adapter capability has to be added once per block, and
// nothing notices when it is added once in total. This is what notices.
//
// The assertion is BEHAVIOURAL -- admit a scope in the RBAC table, then ask the adapter's own gate.
// Asserting a non-nil checker would pass for one wired to the wrong channel, which is a live hazard
// in a loop: a single closure captured by reference would wire every adapter to the last channel
// name in the map, and an admission on Signal would silently open Matrix.
func TestChatAdmission_EveryCapableAdapterIsWiredAndScoped(t *testing.T) {
	b := allChannelsBuilder(t)
	rbac := db.NewRBACRepository(b.store)
	ctx := context.Background()

	var capable []string
	for name, adapter := range b.router.Adapters() {
		if _, ok := adapter.(channel.ChatAdmitter); ok {
			capable = append(capable, name)
		}
	}
	sort.Strings(capable)
	if len(capable) < 2 {
		t.Fatalf("only %d adapter(s) implement ChatAdmitter (%v); the gate would pass while the parity it guards does not exist",
			len(capable), capable)
	}

	for _, name := range capable {
		admitter := b.router.GetAdapter(name).(channel.ChatAdmitter)
		scopeID := scopeIDFor(name)

		if admitter.IsScopeAllowed(scopeID) {
			t.Fatalf("%s: the fixture scope must start DENIED or this proves nothing", name)
		}
		if err := rbac.AdmitChat(ctx, name, scopeID, "operator"); err != nil {
			t.Fatalf("%s: admit chat: %v", name, err)
		}
		if !admitter.IsScopeAllowed(scopeID) {
			t.Errorf("channel %q: a chat admitted via /admit does not pass the gate. The live admission "+
				"checker is not wired for this channel, so an operator here must hand-edit config and restart -- "+
				"the workflow F18 exists to eliminate.", name)
		}
	}

	// Cross-channel: an admission recorded for ONE channel must not open the same id on another.
	for _, name := range capable {
		other := scopeIDFor(name)
		for _, victim := range capable {
			if victim == name {
				continue
			}
			if b.router.GetAdapter(victim).(channel.ChatAdmitter).IsScopeAllowed(other) {
				t.Errorf("an admission recorded for %q admitted the same id on %q: the wiring closure captured "+
					"the wrong channel name, so /admit on one channel opens every other", name, victim)
			}
		}
	}
}

// scopeIDFor returns an id in each channel's own address shape. Telegram parses its scope as an
// int64 and rejects anything else, so a single shared literal would silently test nothing there.
func scopeIDFor(channelName string) string {
	switch channelName {
	case "telegram":
		return "-1001234567890"
	case "matrix":
		return "!room-admit-probe:example"
	case "signal":
		return "+15550001111"
	default:
		return "admit-probe-" + channelName
	}
}

// Live admission must EXTEND the config allowlist, never replace it. An adapter that started
// answering only from the RBAC table would lock out every operator whose access comes from config.
func TestChatAdmission_ConfigAllowlistStillGrantsAccess(t *testing.T) {
	b := allChannelsBuilder(t)

	signal, _ := b.router.GetAdapter("signal").(channel.ChatAdmitter)
	if signal == nil {
		t.Fatal("signal must be registered")
	}
	// Nothing is admitted in the RBAC table, and DefaultConfig leaves the allowlist empty with
	// deny-on-empty, so this is the "denied" baseline the config path has to be able to override.
	if signal.IsScopeAllowed("+15559999999") {
		t.Error("an unlisted, unadmitted sender must be denied")
	}

	allowed := channel.NewSignalAdapter(channel.SignalConfig{
		PhoneNumber:    "+15550000000",
		DaemonURL:      "http://127.0.0.1:8080",
		AllowedNumbers: []string{"+15551234567"},
		DenyOnEmpty:    true,
	})
	if !allowed.IsScopeAllowed("+15551234567") {
		t.Error("a sender in the operator's config allowlist must still be allowed with no /admit involved")
	}
	if allowed.IsScopeAllowed("+15559999999") {
		t.Error("a sender that is neither listed nor admitted must be denied")
	}
}

// Matrix fails CLOSED on an empty allowlist, so its admission check has to run BEFORE that decision
// or /admit could never admit anything there. Ordering that is correct on three channels and wrong
// on the fourth is the same class of defect as wiring three of four.
func TestChatAdmission_MatrixAdmissionBeatsItsFailClosedEmptyAllowlist(t *testing.T) {
	b := allChannelsBuilder(t)
	matrix, _ := b.router.GetAdapter("matrix").(channel.ChatAdmitter)
	if matrix == nil {
		t.Fatal("matrix must be registered")
	}
	const room = "!closed-room:example"
	if matrix.IsScopeAllowed(room) {
		t.Fatal("matrix must deny an unknown room on an empty allowlist")
	}
	if err := db.NewRBACRepository(b.store).AdmitChat(context.Background(), "matrix", room, "operator"); err != nil {
		t.Fatalf("admit: %v", err)
	}
	if !matrix.IsScopeAllowed(room) {
		t.Error("matrix has an EMPTY allowlist and fails closed, so an admission check placed after that " +
			"decision never runs: /admit would be permanently inert on this channel")
	}
}

// A lookup failure must be treated as NOT admitted. Fail-open here would turn a database blip into
// an open door on every channel at once.
func TestChatAdmission_FailsClosedWhenTheLookupErrors(t *testing.T) {
	b := allChannelsBuilder(t)
	signal, _ := b.router.GetAdapter("signal").(channel.ChatAdmitter)
	if signal == nil {
		t.Fatal("signal must be registered")
	}
	if _, err := b.store.ExecContext(context.Background(), `DROP TABLE rbac_admitted_chats`); err != nil {
		t.Fatalf("drop rbac_admitted_chats: %v", err)
	}
	if signal.IsScopeAllowed("+15550001111") {
		t.Error("the admission lookup failed, so the answer is NOT ADMITTED; fail-open would make a database blip an open door")
	}
}
