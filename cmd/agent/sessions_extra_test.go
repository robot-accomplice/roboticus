package agent

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/db"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestSessionReadCmds_DoNotUseSessionsAPILoopback(t *testing.T) {
	configureSessionTestDB(t, func(store *db.Store) {
		insertTestSession(t, store, "s123", "default", "test", "Bot")
		insertTestMessage(t, store, "m1", "s123", "user", "Hello")
	})

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := sessionsListCmd.RunE(sessionsListCmd, nil); err != nil {
		t.Fatalf("sessions list: %v", err)
	}
	if err := sessionsShowCmd.RunE(sessionsShowCmd, []string{"s123"}); err != nil {
		t.Fatalf("sessions show: %v", err)
	}
	if err := sessionsExportCmd.RunE(sessionsExportCmd, []string{"s123"}); err != nil {
		t.Fatalf("sessions export: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("session read commands made %d API call(s), want 0", apiCalls)
	}
}

func TestSessionCRUDCmds_DoNotUseSessionsAPILoopback(t *testing.T) {
	configureSessionTestDB(t, func(store *db.Store) {
		insertTestSession(t, store, "s123", "default", "test", "Bot")
		insertTestSession(t, store, "s456", "default", "backfill", "")
		insertTestMessage(t, store, "m456", "s456", "user", "Backfill this nickname")
	})

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := sessionsCreateCmd.RunE(sessionsCreateCmd, []string{"default"}); err != nil {
		t.Fatalf("sessions create: %v", err)
	}
	if err := sessionsDeleteCmd.RunE(sessionsDeleteCmd, []string{"s123"}); err != nil {
		t.Fatalf("sessions delete: %v", err)
	}
	if err := sessionsBackfillNicknamesCmd.RunE(sessionsBackfillNicknamesCmd, nil); err != nil {
		t.Fatalf("sessions backfill nicknames: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("session CRUD commands made %d API call(s), want 0", apiCalls)
	}
}

func TestSessionsBackfillNicknamesCmd_LocalStore(t *testing.T) {
	configureSessionTestDB(t, func(store *db.Store) {
		insertTestSession(t, store, "s123", "default", "test", "")
		insertTestMessage(t, store, "m1", "s123", "user", "Session nickname from first message")
	})

	if err := sessionsBackfillNicknamesCmd.RunE(sessionsBackfillNicknamesCmd, nil); err != nil {
		t.Fatalf("sessions backfill nicknames: %v", err)
	}

	data, err := readLocalSession(t.Context(), "s123")
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	if data["nickname"] != "Session nickname from first message" {
		t.Fatalf("nickname = %v, want first user message", data["nickname"])
	}
}

func TestSessionsShowAndExportCmd_LocalStore(t *testing.T) {
	configureSessionTestDB(t, func(store *db.Store) {
		insertTestSession(t, store, "s123", "default", "test", "Bot")
		insertTestMessage(t, store, "m1", "s123", "user", "Hello")
		insertTestMessage(t, store, "m2", "s123", "assistant", strings.Repeat("x", 200))
	})

	if err := sessionsShowCmd.RunE(sessionsShowCmd, []string{"s123"}); err != nil {
		t.Fatalf("sessions show: %v", err)
	}
	if err := sessionsExportCmd.RunE(sessionsExportCmd, []string{"s123"}); err != nil {
		t.Fatalf("sessions export json: %v", err)
	}
	_ = sessionsExportCmd.Flags().Set("format", "markdown")
	defer func() { _ = sessionsExportCmd.Flags().Set("format", "json") }()
	if err := sessionsExportCmd.RunE(sessionsExportCmd, []string{"s123"}); err != nil {
		t.Fatalf("sessions export markdown: %v", err)
	}
}

func TestSessionsListCmd_LocalStore(t *testing.T) {
	configureSessionTestDB(t, func(store *db.Store) {
		for _, row := range []struct {
			id       string
			agentID  string
			scopeKey string
			nickname string
		}{
			{"s1", "default", "test", "Bot1"},
			{"s2", "coder", "dev", "Bot2"},
			{"s3", "default", "prod", "Bot3"},
		} {
			insertTestSession(t, store, row.id, row.agentID, row.scopeKey, row.nickname)
		}
	})

	if err := sessionsListCmd.RunE(sessionsListCmd, nil); err != nil {
		t.Fatalf("sessions list multiple: %v", err)
	}
}

func TestSessionsCreateAndDeleteCmd_LocalStore(t *testing.T) {
	configureSessionTestDB(t, nil)

	out := captureAgentStdout(t, func() {
		err := sessionsCreateCmd.RunE(sessionsCreateCmd, []string{"default"})
		if err != nil {
			t.Fatalf("sessions create: %v", err)
		}
	})
	if !strings.Contains(out, "Session created:") {
		t.Fatalf("create output missing session id:\n%s", out)
	}

	data, err := readLocalSessions(t.Context(), 10)
	if err != nil {
		t.Fatalf("read sessions after create: %v", err)
	}
	sessions, _ := data["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("created sessions = %d, want 1", len(sessions))
	}
	sessionMap, _ := sessions[0].(map[string]any)
	sessionID, _ := sessionMap["id"].(string)
	if sessionID == "" {
		t.Fatalf("created session missing id: %#v", sessionMap)
	}

	if err := sessionsDeleteCmd.RunE(sessionsDeleteCmd, []string{sessionID}); err != nil {
		t.Fatalf("sessions delete: %v", err)
	}
	data, err = readLocalSessions(t.Context(), 10)
	if err != nil {
		t.Fatalf("read sessions after delete: %v", err)
	}
	sessions, _ = data["sessions"].([]any)
	if len(sessions) != 0 {
		t.Fatalf("sessions after delete = %d, want 0", len(sessions))
	}
}

func TestSessionsDeleteCmd_NotFound(t *testing.T) {
	configureSessionTestDB(t, nil)
	err := sessionsDeleteCmd.RunE(sessionsDeleteCmd, []string{"nonexistent"})
	if err == nil {
		t.Fatal("expected error for missing session")
	}
}

func TestSessionsShowCmd_MissingSession(t *testing.T) {
	configureSessionTestDB(t, nil)
	if err := sessionsShowCmd.RunE(sessionsShowCmd, []string{"s999"}); err == nil {
		t.Fatal("expected error for missing session")
	}
}

func TestSessionsExportCmd_MissingSession(t *testing.T) {
	configureSessionTestDB(t, nil)
	if err := sessionsExportCmd.RunE(sessionsExportCmd, []string{"nonexistent"}); err == nil {
		t.Fatal("expected error for missing session")
	}
}

func configureSessionTestDB(t *testing.T, seed func(*db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	old := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("database.path", old)
		viper.Set("server.port", oldPort)
	})
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open sessions db: %v", err)
	}
	if seed != nil {
		seed(store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close sessions db: %v", err)
	}
}

func insertTestSession(t *testing.T, store *db.Store, id, agentID, scopeKey, nickname string) {
	t.Helper()
	_, err := store.ExecContext(t.Context(),
		`INSERT INTO sessions (id, agent_id, scope_key, status, nickname)
		 VALUES (?, ?, ?, 'active', ?)`,
		id, agentID, scopeKey, nickname)
	if err != nil {
		t.Fatalf("insert session %s: %v", id, err)
	}
}

func insertTestMessage(t *testing.T, store *db.Store, id, sessionID, role, content string) {
	t.Helper()
	_, err := store.ExecContext(t.Context(),
		`INSERT INTO session_messages (id, session_id, role, content)
		 VALUES (?, ?, ?, ?)`,
		id, sessionID, role, content)
	if err != nil {
		t.Fatalf("insert message %s: %v", id, err)
	}
}

func captureAgentStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = write
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = buf.ReadFrom(read)
		close(done)
	}()
	fn()
	_ = write.Close()
	os.Stdout = original
	<-done
	return buf.String()
}
