package channels

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

// TestChannelGuides_AllSnippetsLoadWithZeroUnknownKeysAndValidate pins KOP-386:
// every guide snippet must decode strictly into core.Config with zero unknown
// keys and pass core.Config.Validate().
func TestChannelGuides_AllSnippetsLoadWithZeroUnknownKeysAndValidate(t *testing.T) {
	requiredPlatforms := []string{"telegram", "slack", "email", "calendar", "discord", "whatsapp", "signal", "matrix"}
	for _, p := range requiredPlatforms {
		if _, ok := channelGuides[p]; !ok {
			t.Fatalf("missing guide for required platform %q", p)
		}
	}

	for platform, snippet := range channelGuides {
		t.Run(platform, func(t *testing.T) {
			cfg := core.DefaultConfig()
			dec := toml.NewDecoder(strings.NewReader(snippet))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&cfg); err != nil {
				t.Fatalf("guide %q failed strict TOML decode (unknown or misplaced key): %v", platform, err)
			}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("guide %q produced invalid config: %v", platform, err)
			}
		})
	}

	// Specific KOP-386 content assertions.
	if !strings.Contains(channelGuides["slack"], `mode = "user"`) || !strings.Contains(channelGuides["slack"], "xoxp-") {
		t.Error("slack guide must document required mode and user mode (xoxp-)")
	}
	for _, want := range []string{"Google Workspace", "authserv_id", "[dkim]", "use_oauth2"} {
		if !strings.Contains(channelGuides["email"], want) {
			t.Errorf("email guide missing %q", want)
		}
	}
	if _, err := formatChannelGuide("calendar"); err != nil {
		t.Fatalf("formatChannelGuide(calendar): %v", err)
	}
}

func setupIsolatedChannelConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testutil.SetHome(t, dir)
	cfgPath := filepath.Join(dir, "roboticus.toml")
	cfg := core.DefaultConfig()
	cfg.ProvidersFile = ""
	cfg.Agent.Workspace = filepath.Join(dir, "workspace")
	cfg.Database.Path = filepath.Join(dir, "state.db")
	raw, err := toml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	prev := core.ConfigFilePath()
	core.SetConfigFilePathOverride(cfgPath)
	viper.SetConfigFile(cfgPath)
	t.Cleanup(func() {
		core.SetConfigFilePathOverride(prev)
		viper.Reset()
	})
	t.Setenv("ROBOTICUS_CONFIG", cfgPath)
	return cfgPath
}

func TestConnectAndDisconnect_Telegram(t *testing.T) {
	cfgPath := setupIsolatedChannelConfig(t)

	var out bytes.Buffer
	in := strings.NewReader("123456:ABC-test-token\n1000000001\n")
	if err := ConnectChannel(context.Background(), "telegram", in, &out); err != nil {
		t.Fatalf("ConnectChannel(telegram): %v", err)
	}
	if !strings.Contains(out.String(), "Restart the daemon") {
		t.Fatalf("expected restart notice in output, got: %s", out.String())
	}

	loaded, err := cmdutil.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Channels.Telegram == nil || !loaded.Channels.Telegram.Enabled {
		t.Fatalf("telegram config not enabled: %+v", loaded.Channels.Telegram)
	}
	if len(loaded.Channels.Telegram.AllowedChatIDs) != 1 || loaded.Channels.Telegram.AllowedChatIDs[0] != 1000000001 {
		t.Fatalf("allowed_chat_ids = %v, want [1000000001]", loaded.Channels.Telegram.AllowedChatIDs)
	}
	foundOp := false
	for _, id := range loaded.Security.OperatorSenderIDs {
		if id == "telegram:1000000001" {
			foundOp = true
		}
	}
	if !foundOp {
		t.Fatalf("operator_sender_ids = %v, want telegram:1000000001", loaded.Security.OperatorSenderIDs)
	}

	ks, err := keystore.OpenKeystoreMachineForConfig(&loaded)
	if err != nil {
		t.Fatalf("OpenKeystoreMachineForConfig: %v", err)
	}
	if got, err := ks.Get("telegram_bot_token"); err != nil || got != "123456:ABC-test-token" {
		t.Fatalf("keystore telegram_bot_token = (%q, %v), want token", got, err)
	}

	// Disconnect with interactive confirmation.
	out.Reset()
	if err := DisconnectChannel("telegram", false, strings.NewReader("y\n"), &out); err != nil {
		t.Fatalf("DisconnectChannel(telegram): %v", err)
	}
	_ = cfgPath
	reloaded, err := cmdutil.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig after disconnect: %v", err)
	}
	if reloaded.Channels.Telegram != nil {
		t.Fatalf("expected telegram section removed after disconnect, got %+v", reloaded.Channels.Telegram)
	}
	ks2, err := keystore.OpenKeystoreMachineForConfig(&reloaded)
	if err != nil {
		t.Fatalf("OpenKeystoreMachineForConfig after disconnect: %v", err)
	}
	if _, err := ks2.Get("telegram_bot_token"); err == nil {
		t.Fatal("expected telegram_bot_token deleted from keystore after disconnect")
	}
}

func TestConnectChannel_SlackUserModeAndEmailAndCalendar(t *testing.T) {
	cfgPath := setupIsolatedChannelConfig(t)

	// 1. Slack user mode
	var out bytes.Buffer
	slackIn := strings.NewReader("user\nxoxp-user-secret\nxapp-socket-secret\nU01234567\nC09876543\n")
	if err := ConnectChannel(context.Background(), "slack", slackIn, &out); err != nil {
		t.Fatalf("ConnectChannel(slack): %v", err)
	}

	// 2. Email Gmail preset
	out.Reset()
	emailIn := strings.NewReader("gmail\nduncan@example.com\n\njon@example.com\nmx.google.com\npassword\napp-pass-secret\n")
	if err := ConnectChannel(context.Background(), "email", emailIn, &out); err != nil {
		t.Fatalf("ConnectChannel(email): %v", err)
	}

	// 3. Calendar
	out.Reset()
	calIn := strings.NewReader("https://apidata.googleusercontent.com/caldav/v2/duncan@example.com/events\nduncan@example.com\nAsia/Dubai\nMon-Fri 09:00-17:00\n3\npassword\ncal-pass-secret\n")
	if err := ConnectChannel(context.Background(), "calendar", calIn, &out); err != nil {
		t.Fatalf("ConnectChannel(calendar): %v", err)
	}

	_ = cfgPath
	loaded, err := cmdutil.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Channels.Slack == nil || loaded.Channels.Slack.Mode != core.SlackModeUser {
		t.Fatalf("slack = %+v, want user mode", loaded.Channels.Slack)
	}
	if loaded.Channels.Email == nil || loaded.Channels.Email.AuthservID != "mx.google.com" || !loaded.DKIM.Enabled {
		t.Fatalf("email = %+v dkim.enabled=%v", loaded.Channels.Email, loaded.DKIM.Enabled)
	}
	if loaded.Channels.Calendar == nil || loaded.Channels.Calendar.TimeZone != "Asia/Dubai" || loaded.Channels.Calendar.ProposedSlotCount != 3 {
		t.Fatalf("calendar = %+v", loaded.Channels.Calendar)
	}

	ks, err := keystore.OpenKeystoreMachineForConfig(&loaded)
	if err != nil {
		t.Fatalf("OpenKeystoreMachineForConfig: %v", err)
	}
	for k, want := range map[string]string{
		"slack_user_token":  "xoxp-user-secret",
		"slack_app_token":   "xapp-socket-secret",
		"email_password":    "app-pass-secret",
		"calendar_password": "cal-pass-secret",
	} {
		if got, err := ks.Get(k); err != nil || got != want {
			t.Errorf("keystore[%q] = (%q, %v), want %q", k, got, err, want)
		}
	}
}
