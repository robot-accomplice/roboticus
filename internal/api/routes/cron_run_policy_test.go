package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// The EA creates its briefing and inbox-check jobs through this API. If the handler dropped the
// run policy fields, the jobs would be created without a late window or active hours and would
// catch up at 15:00 and check mail at 03:00, with no error to show it.
func TestCreateCronJob_StoresRunPolicy(t *testing.T) {
	store := testutil.TempStore(t)
	handler := CreateCronJob(store, "", core.AuthorityPeer, nil)
	body := `{"name":"inbox","schedule_kind":"interval","schedule_every_ms":900000,"agent_id":"a1","payload_json":"{}",
		"late_window_ms":1800000,"active_hours":"TZ=Asia/Dubai 08:00-18:00","silent":true}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var late int64
	var hours string
	var silent bool
	if err := store.QueryRowContext(bgCtx,
		`SELECT late_window_ms, active_hours, silent FROM cron_jobs WHERE name = 'inbox'`).Scan(&late, &hours, &silent); err != nil {
		t.Fatal(err)
	}
	if late != 1800000 || hours != "TZ=Asia/Dubai 08:00-18:00" || !silent {
		t.Fatalf("stored policy = (%d, %q, %v)", late, hours, silent)
	}
}

// A malformed window is the author's mistake; the API must say so with 400, not store a job that
// never runs.
func TestCreateCronJob_RejectsMalformedActiveHours(t *testing.T) {
	store := testutil.TempStore(t)
	handler := CreateCronJob(store, "", core.AuthorityPeer, nil)
	body := `{"name":"inbox","schedule_kind":"cron","schedule_expr":"0 9 * * *","agent_id":"a1","payload_json":"{}","active_hours":"8-18"}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs", strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}
