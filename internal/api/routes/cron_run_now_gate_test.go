package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/testutil"
)

// Run-now bypasses the cron tick, so it must enforce the feature gate itself: a job whose feature has
// unset settings must not run, must answer 409, and the body must name the missing key.
func TestRunCronJobNow_BlockedByUnsetFeatureSetting(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, requires_feature)
		 VALUES ('cj-gated', 'gated-job', 1, 'cron', '0 * * * *', 'agent1', '{}', 'linear_sync')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	gate := configstate.NewFeatureGate(store, []configstate.AppSettingDecl{{
		Key: "linear.team_id", Type: configstate.SettingTypeString, Description: "d", Feature: "linear_sync",
	}})
	ran := false
	handler := RunCronJobNow(stubCronRunner{
		run: func(context.Context, pipeline.Config, pipeline.Input) (*pipeline.Outcome, error) {
			ran = true
			return &pipeline.Outcome{Content: "ok"}, nil
		},
	}, store, gate, "CronBot")

	rec := httptest.NewRecorder()
	chiRouter("POST", "/api/cron/jobs/{id}/run", handler).
		ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs/cj-gated/run", nil))

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "linear.team_id") {
		t.Fatalf("response must name the missing key: %s", rec.Body.String())
	}
	if ran {
		t.Fatal("blocked job executed")
	}
}

// A cron job definition declares its feature at creation, and the declaration is stored.
func TestCreateCronJob_StoresRequiresFeature(t *testing.T) {
	store := testutil.TempStore(t)
	body := `{"name":"j","schedule_kind":"cron","schedule_expr":"0 9 * * *","agent_id":"a1","payload_json":"{}","requires_feature":"linear_sync"}`
	rec := httptest.NewRecorder()
	gate := configstate.NewFeatureGate(store, []configstate.AppSettingDecl{{
		Key: "linear.team_id", Type: configstate.SettingTypeString, Description: "d", Feature: "linear_sync",
	}})
	CreateCronJob(store, "", core.AuthorityPeer, gate).ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got string
	if err := store.QueryRowContext(bgCtx, `SELECT COALESCE(requires_feature,'') FROM cron_jobs WHERE name = 'j'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "linear_sync" {
		t.Fatalf("requires_feature = %q, want linear_sync", got)
	}
}

// A requires_feature no manifest declares is a typo or an app that is not installed. Create must
// refuse it with a message naming the feature, and must store nothing.
func TestCreateCronJob_RejectsUndeclaredFeature(t *testing.T) {
	store := testutil.TempStore(t)
	gate := configstate.NewFeatureGate(store, nil)
	body := `{"name":"typo","schedule_kind":"cron","schedule_expr":"0 9 * * *","agent_id":"a1","payload_json":"{}","requires_feature":"linear_snyc"}`
	rec := httptest.NewRecorder()
	CreateCronJob(store, "", core.AuthorityPeer, gate).ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs", strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "linear_snyc") {
		t.Fatalf("message must name the feature: %s", rec.Body.String())
	}
	var n int
	if err := store.QueryRowContext(bgCtx, `SELECT COUNT(*) FROM cron_jobs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rejected job was stored: n=%d err=%v", n, err)
	}
}

// A job that already exists with an undeclared feature (created before the app was removed, say)
// must not run via run-now: 409, and the runner is never called.
func TestRunCronJobNow_UndeclaredFeatureRefused(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, requires_feature)
		 VALUES ('cj-typo', 'typo-job', 1, 'cron', '0 * * * *', 'agent1', '{}', 'linear_snyc')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	ran := false
	handler := RunCronJobNow(stubCronRunner{
		run: func(context.Context, pipeline.Config, pipeline.Input) (*pipeline.Outcome, error) {
			ran = true
			return &pipeline.Outcome{Content: "ok"}, nil
		},
	}, store, configstate.NewFeatureGate(store, nil), "CronBot")
	rec := httptest.NewRecorder()
	chiRouter("POST", "/api/cron/jobs/{id}/run", handler).
		ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs/cj-typo/run", nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "linear_snyc") {
		t.Fatalf("status = %d, want 409 naming the feature: %s", rec.Code, rec.Body.String())
	}
	if ran {
		t.Fatal("job with an undeclared feature executed")
	}
}
