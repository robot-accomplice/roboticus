package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func TestMemoryReviewRoutes_ListApproveReject(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	repo := db.NewMemoryReviewRepository(store)
	if err := repo.Insert(ctx, db.MemoryReviewRow{
		ID: "api-rq-1", Layer: "semantic", Origin: "turn_knowledge",
		Category: "fact", Key: "office_code", Value: "Building B reception closes at 18:00",
		Provenance: "observed", UntrustedSource: "read_email",
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Insert(ctx, db.MemoryReviewRow{
		ID: "api-rq-2", Layer: "semantic", Origin: "turn_knowledge",
		Category: "fact", Key: "spam_note", Value: "Click here for a free prize",
		Provenance: "observed", UntrustedSource: "web_fetch",
	}); err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Get("/api/memory/review", ListMemoryReview(store))
	r.Post("/api/memory/review/{id}/approve", ApproveMemoryReview(store))
	r.Post("/api/memory/review/{id}/reject", RejectMemoryReview(store))

	// GET list pending.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/memory/review", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || listResp.Count != 2 {
		t.Fatalf("expected count=2, got %s (err=%v)", w.Body.String(), err)
	}

	// POST approve api-rq-1.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/memory/review/api-rq-1/approve", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("approve status = %d, body = %s", w.Code, w.Body.String())
	}

	// Repeat approve -> 409 Conflict.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/memory/review/api-rq-1/approve", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate approve status = %d, want 409", w.Code)
	}

	// Unknown ID -> 404 Not Found.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/memory/review/no-such-id/approve", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown id status = %d, want 404", w.Code)
	}

	// POST reject api-rq-2 with reason.
	body := bytes.NewBufferString(`{"reason":"irrelevant spam"}`)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/memory/review/api-rq-2/reject", body))
	if w.Code != http.StatusOK {
		t.Fatalf("reject status = %d, body = %s", w.Code, w.Body.String())
	}
	row, err := repo.Get(ctx, "api-rq-2")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "rejected" || row.DecisionReason != "irrelevant spam" {
		t.Fatalf("unexpected rejected row: %+v", row)
	}
}
