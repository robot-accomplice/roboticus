package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
)

// The session read models are what the dashboard and every REST and WebSocket client render.
// sessions, turns and session_messages store INTEGER epoch milliseconds since migration 199
// (KOP-434), so a producer that passes a scanned column straight through sends the client the
// digits "1764..." and every time shown in the interface is wrong. These tests hold the producers
// to emitting a timestamp a client can parse.
func openProducerTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "producers.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func seedProducerSession(t *testing.T, store *db.Store) string {
	t.Helper()
	ctx := context.Background()
	repo := db.NewSessionRepository(store)
	id := db.NewID()
	if err := repo.CreateSession(ctx, id, "agent1", "api"); err != nil {
		t.Fatal(err)
	}
	if err := repo.StoreMessage(ctx, db.NewID(), id, "user", "Hello"); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateTurn(ctx, db.NewID(), id); err != nil {
		t.Fatal(err)
	}
	return id
}

func wantParsableTime(t *testing.T, field string, value any) {
	t.Helper()
	s, ok := value.(string)
	if !ok {
		t.Errorf("%s must be a string timestamp, got %T (%v)", field, value, value)
		return
	}
	if _, err := time.Parse(time.RFC3339, s); err != nil {
		t.Errorf("%s must be a timestamp a client can parse; got %q", field, s)
	}
}

func TestBuildSessionsPayload_ReturnsParsableTimes(t *testing.T) {
	store := openProducerTestStore(t)
	seedProducerSession(t, store)

	out, err := BuildSessionsPayload(context.Background(), store, SessionListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	list := out["sessions"].([]map[string]any)
	if len(list) != 1 {
		t.Fatalf("want the one seeded session, got %d", len(list))
	}
	for _, f := range []string{"created_at", "updated_at", "last_activity_at"} {
		wantParsableTime(t, "BuildSessionsPayload "+f, list[0][f])
	}
}

func TestBuildSessionDetailPayload_ReturnsParsableTimes(t *testing.T) {
	store := openProducerTestStore(t)
	id := seedProducerSession(t, store)

	out, err := BuildSessionDetailPayload(context.Background(), store, id)
	if err != nil {
		t.Fatal(err)
	}

	session := out["session"].(map[string]any)
	for _, f := range []string{"created_at", "updated_at"} {
		wantParsableTime(t, "session "+f, session[f])
	}

	messages := out["messages"].([]map[string]string)
	if len(messages) != 1 {
		t.Fatalf("want the one seeded message, got %d", len(messages))
	}
	wantParsableTime(t, "message created_at", messages[0]["created_at"])

	turns := out["turns"].([]map[string]any)
	if len(turns) != 1 {
		t.Fatalf("want the one seeded turn, got %d", len(turns))
	}
	wantParsableTime(t, "turn created_at", turns[0]["created_at"])
}

// GetTurn reads session_messages through ListTurnMessages, so it carries the same epoch-ms
// conversion duty as the session producers above.
func TestGetTurn_ReturnsParsableMessageTimes(t *testing.T) {
	store := openProducerTestStore(t)
	id := seedProducerSession(t, store)

	router := chi.NewRouter()
	router.Get("/api/turns/{id}", GetTurn(store))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/turns/"+id, nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Messages []map[string]string `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Messages) != 1 {
		t.Fatalf("want the one seeded message, got %d", len(body.Messages))
	}
	wantParsableTime(t, "GetTurn message created_at", body.Messages[0]["created_at"])
}
