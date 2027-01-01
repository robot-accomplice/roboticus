package daemon

import (
	"path/filepath"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/mailruntime"
)

// WHY: the persona tool surface (KOP-419) is a FIXED list of tool names held in
// semantics_persona.go. A name in that list that no tool registers under is silent: the
// boot intersection drops it, the frozen surface is quietly short by one tool, and the
// persona cannot do the thing the operator configured it to do. This test caught
// "fetch_url", which was never a tool name at all but a model-side argument alias.
//
// It registers the builtin tools against a config where every channel the persona uses
// is enabled and its credentials resolve, because 25 of the 27 persona tools are
// registered conditionally. Nothing here reaches the network: the tool constructors
// build clients and keep them, and the registry is discarded.
func TestPersonaToolNamesAreRegisterableBuiltins(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(t.TempDir(), "ks.enc"), Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	for name, secret := range map[string]string{
		channel.DefaultSlackUserTokenKeystoreName: "xoxp-test",
		mailruntime.SecretEmailPassword:           "mail-pw",
		"cal_pw":                                  "cal-pw",
	} {
		if err := ks.Set(name, secret); err != nil {
			t.Fatal(err)
		}
	}

	cfg := core.DefaultConfig()
	cfg.WebTools.HTTPFetchEnabled = true
	cfg.WebTools.WebSearchEnabled = true
	cfg.WebTools.WebSearchURL = "https://api.search.example.com/search"
	cfg.Channels.Email = &core.EmailConfig{
		Enabled: true, IMAPHost: "imap.example.com", SMTPHost: "smtp.example.com",
		Username: "ea@example.com", FromAddress: "ea@example.com",
	}
	cfg.Channels.Calendar = &core.CalendarConfig{
		Enabled: true, CalDAVURL: "https://dav.example.com/cal/", Username: "ea", CredentialRef: "cal_pw",
		TimeZone: "Asia/Dubai", WorkingHours: "Mon-Fri 09:00-17:00", ProposedSlotCount: 3,
	}
	cfg.Channels.Slack = &core.SlackConfig{Enabled: true, Mode: core.SlackModeUser}
	// A chat channel channel_send may use. Email, calendar and Slack all have their own
	// tools, so none of them registers channel_send.
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}

	reg := agent.NewToolRegistry()
	registerBuiltinTools(reg, &cfg, nil, ks, nil)
	registered := make(map[string]struct{}, len(reg.Names()))
	for _, n := range reg.Names() {
		registered[n] = struct{}{}
	}

	names, unknown := agenttools.PersonaToolNames(agenttools.PersonaGroupNames())
	if len(unknown) > 0 {
		t.Fatalf("PersonaGroupNames returned groups PersonaToolNames does not know: %v", unknown)
	}
	if len(names) == 0 {
		t.Fatal("the persona groups resolved to no tool names at all")
	}
	var missing []string
	for _, n := range names {
		if _, ok := registered[n]; !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("persona tool names that no builtin registers: %v", missing)
	}
}
