package channels

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/channelstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestChannelsReadCmds_DoNotUseChannelsAPILoopback(t *testing.T) {
	configureChannelsTestDB(t, seedChannelsRows)

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		{name: "test", run: func() error { return channelsTestCmd.RunE(channelsTestCmd, []string{"telegram"}) }},
		{name: "dead-letter", run: func() error { return channelsDeadLetterCmd.RunE(channelsDeadLetterCmd, nil) }},
		{name: "replay", run: func() error { return channelsReplayCmd.RunE(channelsReplayCmd, []string{"dlq-1"}) }},
		{name: "mail-smoke", run: func() error {
			_, err := runMailSmoke(t.Context(), mailSmokeRunOptions{poll: true, timeout: time.Second})
			return err
		}},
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

func TestMailSmoke_RequiresExplicitAction(t *testing.T) {
	configureChannelsTestDB(t, nil)

	_, err := runMailSmoke(t.Context(), mailSmokeRunOptions{})
	if err == nil {
		t.Fatalf("mail smoke without --poll or --send-to should fail")
	}
}

func TestChannelsTestCmd_LocalProbe(t *testing.T) {
	configureChannelsTestDB(t, nil)

	result, err := testLocalChannel("telegram")
	if err != nil {
		t.Fatalf("test local channel: %v", err)
	}
	if result.Platform != "telegram" || !result.Configured || !result.Enabled {
		t.Fatalf("unexpected channel probe: %#v", result)
	}
	if result.Note != "" {
		t.Fatalf("service probe should not inject CLI-only note: %#v", result)
	}
	result.Note = channelProbeNote
	if result.Note == "" || result.Note == "healthy" {
		t.Fatalf("channel probe note must clarify non-delivery semantics: %#v", result)
	}
}

func TestChannelsReadCmds_LocalState(t *testing.T) {
	configureChannelsTestDB(t, seedChannelsRows)

	channels, err := readLocalChannels()
	if err != nil {
		t.Fatalf("read local channels: %v", err)
	}
	if !hasChannelStatus(channels, "telegram", "missing_secret") {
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

func TestChannelsListCmd_UsesSharedTableGrammar(t *testing.T) {
	configureChannelsTestDB(t, seedChannelsRows)
	restoreOutput := captureChannelsStdout(t)
	configureChannelsHumanOutput(t)

	if err := channelsListCmd.RunE(channelsListCmd, nil); err != nil {
		t.Fatalf("channels list: %v", err)
	}
	out := restoreOutput()
	for _, required := range []string{"Channel", "Status", core.CLIRuleChar, "telegram", "missing_secret"} {
		if !strings.Contains(out, required) {
			t.Fatalf("channels list output missing %q:\n%s", required, out)
		}
	}
}

func TestChannelsHealthSingle_UsesSharedFieldGrammar(t *testing.T) {
	configureChannelsTestDB(t, seedChannelsRows)
	restoreOutput := captureChannelsStdout(t)
	configureChannelsHumanOutput(t)

	if err := channelsHealthCmd.RunE(channelsHealthCmd, []string{"telegram"}); err != nil {
		t.Fatalf("channels health: %v", err)
	}
	out := restoreOutput()
	for _, required := range []string{"Channel", "telegram", "Status", "missing_secret"} {
		if !strings.Contains(out, required) {
			t.Fatalf("channels health output missing %q:\n%s", required, out)
		}
	}
}

func TestChannelsReplayCmd_LocalState(t *testing.T) {
	configureChannelsTestDB(t, seedChannelsRows)

	result, err := replayLocalDeadLetter(t.Context(), "dlq-1")
	if err != nil {
		t.Fatalf("replay dead letter: %v", err)
	}
	if result["status"] != "replayed" || result["id"] != "dlq-1" {
		t.Fatalf("unexpected replay result: %#v", result)
	}

	deadLetters, err := readLocalDeadLetters(t.Context(), 50)
	if err != nil {
		t.Fatalf("read dead letters: %v", err)
	}
	if deadLetters.Count != 0 || len(deadLetters.Entries) != 0 {
		t.Fatalf("dead letters after replay = count %d entries %#v, want 0", deadLetters.Count, deadLetters.Entries)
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

func configureChannelsHumanOutput(t *testing.T) {
	t.Helper()
	oldJSON := viper.GetBool("json")
	oldQuiet := viper.GetBool("quiet")
	oldColor := viper.GetString("color")
	viper.Set("json", false)
	viper.Set("quiet", false)
	viper.Set("color", "never")
	t.Cleanup(func() {
		viper.Set("json", oldJSON)
		viper.Set("quiet", oldQuiet)
		viper.Set("color", oldColor)
	})
}

func captureChannelsStdout(t *testing.T) func() string {
	t.Helper()
	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = writer
	return func() string {
		t.Helper()
		_ = writer.Close()
		os.Stdout = original
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, reader)
		_ = reader.Close()
		return buf.String()
	}
}
