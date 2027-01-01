// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/approvalstate"
)

// =============================================================================
// Approval routes
// =============================================================================

type mockApprovalService struct {
	pending  []map[string]any
	all      []map[string]any
	byID     map[string]map[string]any
	errMap   map[string]error
	approved map[string]bool
	denied   map[string]bool
}

func newMockApprovalSvc() *mockApprovalService {
	entry := map[string]any{
		"id":        "apr-1",
		"tool_name": "shell",
		"status":    "pending",
	}
	return &mockApprovalService{
		pending:  []map[string]any{entry},
		all:      []map[string]any{entry},
		byID:     map[string]map[string]any{"apr-1": entry},
		errMap:   make(map[string]error),
		approved: make(map[string]bool),
		denied:   make(map[string]bool),
	}
}

func (m *mockApprovalService) ListAllJSON() []map[string]any     { return m.all }
func (m *mockApprovalService) ListPendingJSON() []map[string]any { return m.pending }
func (m *mockApprovalService) GetJSON(id string) map[string]any  { return m.byID[id] }

// The mock holds its rows in memory already, so a restore is a no-op here. The method exists
// because the interface requires it: the compile error is the signal that a new service must
// decide how it rehydrates.
func (m *mockApprovalService) RestorePendingApproval(approvalstate.PendingApproval) {}
func (m *mockApprovalService) Approve(id, _ string) error {
	if err, ok := m.errMap[id]; ok {
		return err
	}
	if _, ok := m.byID[id]; !ok {
		return fmt.Errorf("not found")
	}
	m.approved[id] = true
	return nil
}
func (m *mockApprovalService) Deny(id, _, _ string) error {
	if err, ok := m.errMap[id]; ok {
		return err
	}
	if _, ok := m.byID[id]; !ok {
		return fmt.Errorf("not found")
	}
	m.denied[id] = true
	return nil
}

func TestListApprovals_All(t *testing.T) {
	svc := newMockApprovalSvc()
	handler := ListApprovals(svc, nil)
	req := httptest.NewRequest("GET", "/api/approvals", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	approvals := body["approvals"].([]any)
	if len(approvals) != 1 {
		t.Errorf("expected 1 approval, got %d", len(approvals))
	}
}

func TestListApprovals_Pending(t *testing.T) {
	svc := newMockApprovalSvc()
	handler := ListApprovals(svc, nil)
	req := httptest.NewRequest("GET", "/api/approvals?status=pending", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	approvals := body["approvals"].([]any)
	if len(approvals) != 1 {
		t.Errorf("expected 1 pending approval, got %d", len(approvals))
	}
}

func TestListApprovals_NilResult(t *testing.T) {
	svc := &mockApprovalService{
		all:    nil,
		byID:   make(map[string]map[string]any),
		errMap: make(map[string]error),
	}
	handler := ListApprovals(svc, nil)
	req := httptest.NewRequest("GET", "/api/approvals", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	approvals := body["approvals"].([]any)
	if len(approvals) != 0 {
		t.Errorf("expected empty approvals, got %d", len(approvals))
	}
}

func TestGetApproval_Found(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("GET", "/api/approvals/{id}", GetApproval(svc))
	req := httptest.NewRequest("GET", "/api/approvals/apr-1", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["id"] != "apr-1" {
		t.Errorf("id = %v, want apr-1", body["id"])
	}
}

func TestGetApproval_NotFound(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("GET", "/api/approvals/{id}", GetApproval(svc))
	req := httptest.NewRequest("GET", "/api/approvals/nonexistent", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestApproveRequest_Success(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/approve", ApproveRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/approve",
		strings.NewReader(`{"operator":"admin"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "approved" {
		t.Errorf("status = %v, want approved", body["status"])
	}
}

func TestApproveRequest_DefaultOperator(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/approve", ApproveRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/approve",
		strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestApproveRequest_NotFound(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/approve", ApproveRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/nonexistent/approve",
		strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestDenyRequest_Success(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/deny", DenyRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/deny",
		strings.NewReader(`{"operator":"admin","reason":"not needed"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "denied" {
		t.Errorf("status = %v, want denied", body["status"])
	}
}

func TestDenyRequest_DefaultOperator(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/deny", DenyRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/deny",
		strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (operator defaults to api)", rec.Code)
	}
}

func TestDenyRequest_NotFound(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/deny", DenyRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/nonexistent/deny",
		strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// A malformed body must be refused, not silently defaulted: before the fix a JSON
// syntax error was discarded and the request proceeded as operator "api", so a
// corrupted or hostile POST could approve a gated action with fabricated attribution.
func TestApproveRequest_MalformedBodyRefused(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/approve", ApproveRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/approve",
		strings.NewReader(`{"operator": not-json`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for malformed body", rec.Code)
	}
	if svc.approved["apr-1"] {
		t.Error("approval executed despite malformed body")
	}
}

func TestDenyRequest_MalformedBodyRefused(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/deny", DenyRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/deny",
		strings.NewReader(`{"reason": not-json`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for malformed body", rec.Code)
	}
	if svc.denied["apr-1"] {
		t.Error("denial executed despite malformed body")
	}
}

// An EMPTY body stays tolerated (curl without -d): io.EOF is not a malformed body,
// and the operator defaults to "api" exactly as the {} case does.
func TestApproveRequest_EmptyBodyStillDefaults(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/approve", ApproveRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/approve", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for empty body (operator defaults)", rec.Code)
	}
}

// Trailing bytes after the first JSON value are malformed, not tolerated:
// `{}garbage` must not slip through the malformed-body guarantee.
func TestApproveRequest_TrailingGarbageRefused(t *testing.T) {
	svc := newMockApprovalSvc()
	r := chiRouter("POST", "/api/approvals/{id}/approve", ApproveRequest(svc))
	req := httptest.NewRequest("POST", "/api/approvals/apr-1/approve",
		strings.NewReader(`{"operator":"admin"} garbage`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for trailing garbage", rec.Code)
	}
	if svc.approved["apr-1"] {
		t.Error("approval executed despite trailing garbage")
	}
}
