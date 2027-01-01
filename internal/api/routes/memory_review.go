package routes

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/pipeline"
)

const reviewDecidedByAPI = "operator_api"

// ListMemoryReview returns held outside-source memory candidates filtered by ?status=
// (defaults to "pending"; pass "all" to list every status).
func ListMemoryReview(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		if status == "" {
			status = "pending"
		}
		candidates, err := pipeline.ListMemoryReviewCandidates(r.Context(), store, status)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list memory review candidates")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":     status,
			"candidates": candidates,
			"count":      len(candidates),
		})
	}
}

// ApproveMemoryReview promotes a pending memory review candidate into permanent memory.
func ApproveMemoryReview(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(chi.URLParam(r, "id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "candidate id is required")
			return
		}
		if err := pipeline.ApproveMemoryReviewCandidate(r.Context(), store, id, reviewDecidedByAPI); err != nil {
			if errors.Is(err, pipeline.ErrMemoryReviewNotPending) {
				writeError(w, http.StatusConflict, err.Error())
				return
			}
			if strings.Contains(err.Error(), "no candidate") {
				writeError(w, http.StatusNotFound, err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "approved"})
	}
}

// RejectMemoryReview rejects a pending memory review candidate without promoting it.
func RejectMemoryReview(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(chi.URLParam(r, "id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "candidate id is required")
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeError(w, http.StatusBadRequest, "invalid JSON body")
				return
			}
		}
		if err := pipeline.RejectMemoryReviewCandidate(r.Context(), store, id, reviewDecidedByAPI, req.Reason); err != nil {
			if errors.Is(err, pipeline.ErrMemoryReviewNotPending) {
				writeError(w, http.StatusConflict, err.Error())
				return
			}
			if strings.Contains(err.Error(), "no candidate") {
				writeError(w, http.StatusNotFound, err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "rejected"})
	}
}
