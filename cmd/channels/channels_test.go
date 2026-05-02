package channels

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/channelstate"
	"roboticus/internal/db"
	"testing"

	"github.com/spf13/viper"
)

func TestChannelsTestCmd_WithMockServer(t *testing.T) {
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/api/channels/slack/test" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sent": true})
	}))
	defer cleanup()

	err := channelsTestCmd.RunE(channelsTestCmd, []string{"slack"})
	if err != nil {
		t.Fatalf("channels test: %v", err)
	}
}

func TestChannelsReadCmds_DoNotUseChannelsAPILoopback(t *testing.T) {
	configureChannelsTestDB(t, seedChannelsRows)

	apiCalls := 0
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	readCmds := []struct {
		name string
		run  func() error
	}{
		{name: "list", run: func() error { return channelsListCmd.RunE(channelsListCmd, nil) }},
		{name: "health", run: func() error { return channelsHealthCmd.RunE(channelsHealthCmd, nil) }},
		{name: "dead-letter", run: func() error { return channelsDeadLetterCmd.RunE(channelsDeadLetterCmd, nil) }},
	}
	for _, tt := range readCmds {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
		})
	}
	if apiCalls != 0 {
		t.Fatalf("channels read commands made %d API call(s), want 0", apiCalls)
	}
}

func TestChannelsReadCmds_LocalState(t *testing.T) {
	configureChannelsTestDB(t, seedChannelsRows)

	channels, err := readLocalChannels()
	if err != nil {
		t.Fatalf("read local channels: %v", err)
	}
	if !hasChannelStatus(channels, "telegram", "configured_enabled_live_unknown") {
		t.Fatalf("unexpected local channels: %#v", channels)
	}
	deadLetters, err := readLocalDeadLetters(t.Context(), 50)
	if err != nil {
		t.Fatalf("read dead letters: %v", err)
	}
	if deadLetters.Count != 1 || len(deadLetters.Entries) != 1 {
		t.Fatalf("dead letters = count %d entries %#v, want 1", deadLetters.Count, deadLetters.Entries)
	}
	if deadLetters.Entries[0].Channel != "telegram" || deadLetters.Entries[0].Error != "boom" {
		t.Fatalf("unexpected dead letter: %#v", deadLetters.Entries[0])
	}
}

func TestChannelsDeadLetterCmd_EmptyQueue(t *testing.T) {
	configureChannelsTestDB(t, nil)

	err := channelsDeadLetterCmd.RunE(channelsDeadLetterCmd, nil)
	if err != nil {
		t.Fatalf("channels dead-letter empty: %v", err)
	}
}

func hasChannelStatus(channels []channelstate.Channel, name string, status string) bool {
	for _, channel := range channels {
		if channel.Name == name && channel.Status == status {
			return true
		}
	}
	return false
}

func TestChannelsTestCmd_ServerError(t *testing.T) {
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "channel unavailable"})
	}))
	defer cleanup()

	err := channelsTestCmd.RunE(channelsTestCmd, []string{"discord"})
	if err == nil {
		t.Fatal("expected error for 502 response")
	}
}

func configureChannelsTestDB(t *testing.T, seed func(*testing.T, *db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "channels.db")
	configureChannelsTestConfig(t, dbPath)

	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open channels db: %v", err)
	}
	if seed != nil {
		seed(t, store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close channels db: %v", err)
	}
}

func configureChannelsTestConfig(t *testing.T, dbPath string) {
	t.Helper()
	oldDB := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	oldTelegramSet := viper.IsSet("channels.telegram")
	oldTelegramEnabled := viper.GetBool("channels.telegram.enabled")
	oldTelegramTokenRef := viper.GetString("channels.telegram.token_ref")

	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	viper.Set("channels.telegram.enabled", true)
	viper.Set("channels.telegram.token_ref", "telegram_bot_token")

	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("server.port", oldPort)
		if oldTelegramSet {
			viper.Set("channels.telegram.enabled", oldTelegramEnabled)
			viper.Set("channels.telegram.token_ref", oldTelegramTokenRef)
		} else {
			viper.Set("channels.telegram", nil)
		}
	})
}

func seedChannelsRows(t *testing.T, store *db.Store) {
	t.Helper()
	stmt := `INSERT INTO delivery_queue
		(id, channel, recipient_id, content, status, attempts, max_attempts, last_error)
		VALUES ('dlq-1', 'telegram', 'chat-1', 'hello', 'dead_letter', 5, 5, 'boom')`
	if _, err := store.ExecContext(t.Context(), stmt); err != nil {
		t.Fatalf("seed dead letter: %v", err)
	}
}
