package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteProblem(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteProblem(rec, http.StatusBadRequest, "invalid input")

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if ct != "application/problem+json" {
		t.Errorf("Content-Type = %s, want application/problem+json", ct)
	}

	var pd ProblemDetails
	if err := json.NewDecoder(rec.Body).Decode(&pd); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if pd.Type != ProblemTypeBlank {
		t.Errorf("type = %s, want about:blank", pd.Type)
	}
	if pd.Status != 400 {
		t.Errorf("status in body = %d, want 400", pd.Status)
	}
	if pd.Detail != "invalid input" {
		t.Errorf("detail = %s", pd.Detail)
	}
	if pd.Title != "Bad Request" {
		t.Errorf("title = %s, want Bad Request", pd.Title)
	}
}

func TestWriteProblemWithType(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteProblemWithType(rec, http.StatusForbidden, ProblemTypeInjection, "blocked")

	var pd ProblemDetails
	_ = json.NewDecoder(rec.Body).Decode(&pd)
	if pd.Type != ProblemTypeInjection {
		t.Errorf("type = %s", pd.Type)
	}
	if pd.Status != 403 {
		t.Errorf("status = %d", pd.Status)
	}
}

// TestWriteErrorRendersProblemError verifies a *ProblemError unwrapped anywhere
// in the chain renders at its embedded status — the WHY: deeper layers express
// the failure (status + type + detail) and the boundary must honor it rather
// than collapse everything to 500.
func TestWriteErrorRendersProblemError(t *testing.T) {
	rec := httptest.NewRecorder()
	err := fmt.Errorf("wrapped: %w",
		NewProblemError(http.StatusConflict, ProblemTypeBlank, "already exists"))

	WriteError(rec, err)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusConflict)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type = %q, want application/problem+json", ct)
	}
	var pd ProblemDetails
	if err := json.NewDecoder(rec.Body).Decode(&pd); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if pd.Status != http.StatusConflict || pd.Detail != "already exists" {
		t.Errorf("problem = %+v, want status 409 detail 'already exists'", pd)
	}
}

// TestWriteErrorFallsBackTo500 verifies a non-ProblemError degrades safely to
// 500 — a missed wrap must not panic or leak; it becomes a generic server error.
func TestWriteErrorFallsBackTo500(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, errors.New("boom"))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var pd ProblemDetails
	if err := json.NewDecoder(rec.Body).Decode(&pd); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if pd.Detail != "boom" {
		t.Errorf("detail = %q, want 'boom'", pd.Detail)
	}
}
