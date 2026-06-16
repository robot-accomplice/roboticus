// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// =============================================================================
// Approval routes
// =============================================================================

type mockApprovalService struct {
	pending []map[string]any
	all     []map[string]any
	byID    map[string]map[string]any
	errMap  map[string]error
}

func newMockApprovalSvc() *mockApprovalService {
	entry := map[string]any{
		"id":        "apr-1",
		"tool_name": "shell",
		"status":    "pending",
	}
	return &mockApprovalService{
		pending: []map[string]any{entry},
		all:     []map[string]any{entry},
		byID:    map[string]map[string]any{"apr-1": entry},
		errMap:  make(map[string]error),
	}
}

func (m *mockApprovalService) ListAllJSON() []map[string]any     { return m.all }
func (m *mockApprovalService) ListPendingJSON() []map[string]any { return m.pending }
func (m *mockApprovalService) GetJSON(id string) map[string]any  { return m.byID[id] }
func (m *mockApprovalService) Approve(id, _ string) error {
	if err, ok := m.errMap[id]; ok {
		return err
	}
	if _, ok := m.byID[id]; !ok {
		return fmt.Errorf("not found")
	}
	return nil
}
func (m *mockApprovalService) Deny(id, _, _ string) error {
	if err, ok := m.errMap[id]; ok {
		return err
	}
	if _, ok := m.byID[id]; !ok {
		return fmt.Errorf("not found")
	}
	return nil
}

func TestListApprovals_All(t *testing.T) {
	svc := newMockApprovalSvc()
	handler := ListApprovals(svc)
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
	handler := ListApprovals(svc)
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
	handler := ListApprovals(svc)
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
