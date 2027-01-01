package routes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
)

// recordingNotifier captures the topics raised, so a test can assert that an operator's dashboard
// is told to refresh after a write that changes the queue.
type recordingNotifier struct{ topics []string }

func (n *recordingNotifier) NotifyTopicChanged(topic string) { n.topics = append(n.topics, topic) }

// outboundRouter builds the queue's routes over a fresh store, and returns the store so a test can
// seed it through the repository rather than through raw SQL.
func outboundRouter(t *testing.T, notifier *recordingNotifier) (*chi.Mux, *db.Store) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "outbound.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	r := chi.NewRouter()
	r.Get("/api/outbound/writes", GetOutboundWrites(store))
	r.Get("/api/outbound/writes/{id}/attempts", GetOutboundAttempts(store))
	r.Get("/api/outbound/dead-letter", GetOutboundDeadLetters(store))
	r.Post("/api/outbound/dead-letter/{id}/replay", ReplayOutboundDeadLetter(store, notifier))
	r.Post("/api/outbound/prune", PruneOutboundSucceeded(store, notifier))
	return r, store
}

func outboundDo(t *testing.T, r *chi.Mux, method, target string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s %s: body %q is not JSON: %v", method, target, rec.Body.String(), err)
	}
	return rec.Code, body
}

// seedDeadLetter drives one write past its attempt limit against a failing target, which is the
// only way a dead letter is produced: the state must come from the queue, not from a handcrafted row.
func seedDeadLetter(t *testing.T, store *db.Store) string {
	t.Helper()
	repo := db.NewOutboundWriteRepository(store)
	ctx := context.Background()
	id, err := repo.Enqueue(ctx, db.OutboundWrite{Target: "tracker", Payload: `{"issue":"X-1"}`, MaxAttempts: 1})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	fail := func(context.Context, db.OutboundWrite) error { return errors.New("tracker gone") }
	if rep, err := repo.Drain(ctx, time.Now().UTC().Add(time.Hour), 10, fail); err != nil || rep.DeadLettered != 1 {
		t.Fatalf("drain = %+v %v, want one dead letter", rep, err)
	}
	return id
}

// The dead-letter list is the operator's entry point: it must name the write and the error that
// ended it, because those are what decides whether to replay or to fix the target first.
func TestOutboundRoutes_DeadLetterListAndAttempts(t *testing.T) {
	r, store := outboundRouter(t, &recordingNotifier{})
	id := seedDeadLetter(t, store)

	code, body := outboundDo(t, r, "GET", "/api/outbound/dead-letter")
	if code != http.StatusOK {
		t.Fatalf("status %d, want 200: %v", code, body)
	}
	writes, _ := body["writes"].([]any)
	if len(writes) != 1 {
		t.Fatalf("listed %d dead letters, want 1: %v", len(writes), body)
	}
	first, _ := writes[0].(map[string]any)
	if first["id"] != id || first["last_error"] != "tracker gone" {
		t.Errorf("listed %v, want id %q and the final error", first, id)
	}
	if body["dead_letter_count"] != float64(1) {
		t.Errorf("dead_letter_count = %v, want 1", body["dead_letter_count"])
	}

	code, body = outboundDo(t, r, "GET", "/api/outbound/writes/"+id+"/attempts")
	attempts, _ := body["attempts"].([]any)
	if code != http.StatusOK || len(attempts) != 1 {
		t.Fatalf("attempts status %d with %d entries, want 200 and 1: %v", code, len(attempts), body)
	}
}

// A status that the queue does not use must read as a bad request. Answering it with an empty list
// would tell an operator the queue is clear when the real answer is that the question was wrong.
func TestOutboundRoutes_UnknownStatusIsRefused(t *testing.T) {
	r, _ := outboundRouter(t, &recordingNotifier{})
	if code, body := outboundDo(t, r, "GET", "/api/outbound/writes?status=nonsense"); code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %v", code, body)
	}
}

// Replay returns the write to pending and tells the dashboard. An id that is not dead-lettered is a
// 404, so a typo does not read as a successful recovery.
func TestOutboundRoutes_ReplayResetsAndNotifies(t *testing.T) {
	notifier := &recordingNotifier{}
	r, store := outboundRouter(t, notifier)
	id := seedDeadLetter(t, store)

	code, body := outboundDo(t, r, "POST", "/api/outbound/dead-letter/"+id+"/replay")
	if code != http.StatusOK || body["status"] != db.OutboundPending {
		t.Fatalf("replay = %d %v, want 200 pending", code, body)
	}
	if len(notifier.topics) != 1 || notifier.topics[0] != TopicOutbound {
		t.Errorf("raised %v, want one %q notification", notifier.topics, TopicOutbound)
	}
	if code, body := outboundDo(t, r, "POST", "/api/outbound/dead-letter/missing/replay"); code != http.StatusNotFound {
		t.Fatalf("replay of an unknown id = %d %v, want 404", code, body)
	}
}

// The prune is the retention path, and the rule it must keep is that a dead letter survives it: the
// dead letters are the audit trail of writes that never landed.
func TestOutboundRoutes_PruneKeepsDeadLetters(t *testing.T) {
	notifier := &recordingNotifier{}
	r, store := outboundRouter(t, notifier)
	seedDeadLetter(t, store)

	code, body := outboundDo(t, r, "POST", "/api/outbound/prune?older_than_hours=1")
	if code != http.StatusOK || body["removed"] != float64(0) {
		t.Fatalf("prune = %d %v, want 200 and nothing removed", code, body)
	}
	if len(notifier.topics) != 1 {
		t.Errorf("raised %v, want one notification", notifier.topics)
	}
	_, body = outboundDo(t, r, "GET", "/api/outbound/dead-letter")
	if body["dead_letter_count"] != float64(1) {
		t.Errorf("dead_letter_count after prune = %v, want 1", body["dead_letter_count"])
	}
}
