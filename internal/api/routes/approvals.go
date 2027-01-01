package routes

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/approvalstate"
	"roboticus/internal/approvalstate/approvaldb"
	"roboticus/internal/db"
)

// decodeOptionalBody decodes an optional JSON request body. An absent body (io.EOF)
// is legitimate — callers like bare curl POST nothing and take the defaults — but a
// present-and-malformed body must refuse the request rather than silently proceed
// with defaulted fields: an approval executed under a defaulted operator is a
// fabricated attribution (the same class F-SEC-2 closed on the resume path).
// Trailing bytes after the first JSON value are malformed too, or `{}garbage`
// would slip through the guarantee.
func decodeOptionalBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(dst)
	if errors.Is(err, io.EOF) {
		return true
	}
	if err == nil && errors.Is(dec.Decode(new(json.RawMessage)), io.EOF) {
		return true
	}
	writeError(w, http.StatusBadRequest, "invalid JSON body")
	return false
}

// ApprovalService is the interface for approval operations (avoids importing agent).
//
// RestorePendingApproval is required, not optional. The read refills the in-memory projection
// from the database before it projects, so a service that could not do that would show an empty
// queue after a restart. A type assertion that silently missed would put that defect back with
// no signal, so the method is declared here and a missing one is a compile error.
type ApprovalService interface {
	ListAllJSON() []map[string]any
	ListPendingJSON() []map[string]any
	GetJSON(id string) map[string]any
	Approve(id, operator string) error
	Deny(id, operator, reason string) error
	RestorePendingApproval(p approvalstate.PendingApproval)
}

// ListApprovals returns all approval requests.
//
// It takes the store because the database is the source of truth for the pending queue. The
// in-memory projection is empty after a restart, so a read of memory alone told the operator
// there was nothing to decide while live rows counted down to timeout. A nil store projects
// memory only, which is the no-store case.
func ListApprovals(svc ApprovalService, store *db.Store) http.HandlerFunc {
	var src approvalstate.PendingSource
	if store != nil {
		src = approvaldb.New(store)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK,
			approvalstate.ReadApprovals(r.Context(), svc, src, r.URL.Query().Get("status")))
	}
}

// GetApproval returns a single approval request by ID.
func GetApproval(svc ApprovalService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		req := svc.GetJSON(id)
		if req == nil {
			writeError(w, http.StatusNotFound, "approval not found")
			return
		}
		writeJSON(w, http.StatusOK, req)
	}
}

// ApproveRequest approves a pending approval.
func ApproveRequest(svc ApprovalService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")

		var body struct {
			Operator string `json:"operator"`
		}
		if !decodeOptionalBody(w, r, &body) {
			return
		}
		if body.Operator == "" {
			body.Operator = "api"
		}

		if err := svc.Approve(id, body.Operator); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "approved"})
	}
}

// DenyRequest denies a pending approval.
func DenyRequest(svc ApprovalService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")

		var body struct {
			Operator string `json:"operator"`
			Reason   string `json:"reason"`
		}
		if !decodeOptionalBody(w, r, &body) {
			return
		}
		if body.Operator == "" {
			body.Operator = "api"
		}

		if err := svc.Deny(id, body.Operator, body.Reason); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "denied"})
	}
}

// ListStrandedApprovals returns the yield-resume dead-letter queue: approvals whose claimed resume
// failed to complete (e.g. a shutdown mid-resume) and were recorded rather than silently lost (AD-15).
func ListStrandedApprovals(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.NewApprovalsRepository(store).ListStrandedResumes(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, map[string]any{
				"id": row.ID, "tool_name": row.ToolName, "session_id": row.SessionID,
				"status": row.Status, "resume_error": row.ResumeError,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"stranded": out})
	}
}

// ReopenStrandedApproval re-opens a stranded (dead-lettered) yield-resume approval so the reconciler
// resumes it again. OPERATOR-EXPLICIT recovery (AD-15): a claimed resume is never auto-re-run because
// the approved tool may already have executed, so re-opening deliberately bypasses that guard and the
// operator must judge that re-running the approved tool is safe.
func ReopenStrandedApproval(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		reopened, err := db.NewApprovalsRepository(store).ReopenForResume(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !reopened {
			writeError(w, http.StatusNotFound, "no stranded resume with that id")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "reopened"})
	}
}
