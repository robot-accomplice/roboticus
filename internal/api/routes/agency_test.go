package routes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestGetAgencyState_ReturnsSnapshot(t *testing.T) {
	store := routeAgencyStore(t)
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.AgencyLevel = core.AgencyLevelConservative
	if _, err := db.NewAgencyRepository(store).RecordDecision(httptest.NewRequest(http.MethodGet, "/", nil).Context(), agency.Decision{
		CandidateID: "candidate-1",
		Summary:     "Inspect failed cron job",
		Scope:       "scheduler",
		ActionClass: "diagnose",
		Disposition: agency.DispositionExecuteAllowed,
		Reason:      "read-only action is allowed",
	}, cfg.Agency, "ready_to_execute"); err != nil {
		t.Fatalf("record decision: %v", err)
	}

	rec := httptest.NewRecorder()
	GetAgencyState(store, &cfg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/agency/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["enabled"] != true {
		t.Fatalf("enabled = %v", body["enabled"])
	}
	if body["agency_level"] != core.AgencyLevelConservative {
		t.Fatalf("agency_level = %v", body["agency_level"])
	}
	counts, ok := body["disposition_counts"].(map[string]any)
	if !ok {
		t.Fatalf("disposition_counts missing: %#v", body)
	}
	gotCount, ok := counts[agency.DispositionExecuteAllowed].(float64)
	if !ok || gotCount != 1 {
		t.Fatalf("execute_allowed count = %#v", counts[agency.DispositionExecuteAllowed])
	}
}

func routeAgencyStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
