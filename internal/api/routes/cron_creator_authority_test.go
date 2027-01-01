package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/testutil"
)

func routeStoredCreatorAuthority(t *testing.T, store *db.Store, id string) core.AuthorityLevel {
	t.Helper()
	got, err := db.NewCronRepository(store).CreatorAuthority(context.Background(), id)
	if err != nil {
		t.Fatalf("read creator authority for %s: %v", id, err)
	}
	return got
}

// POST /api/cron/jobs records the API's authority, so a job written by a Peer API caller can
// later do only what a Peer can.
func TestCreateCronJob_RecordsAPIAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	handler := CreateCronJob(store, "", core.AuthorityPeer, nil)
	body := `{"name":"api-job","schedule_kind":"cron","schedule_expr":"0 9 * * *","agent_id":"a1","payload_json":"{}"}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	id, _ := jsonBody(t, rec)["id"].(string)
	if got := routeStoredCreatorAuthority(t, store, id); got != core.AuthorityPeer {
		t.Fatalf("API-created job stored creator authority %v; want the API authority (Peer)", got)
	}
}

// PUT /api/cron/jobs/{id} lowers an operator job to the API's authority.
func TestUpdateCronJob_LowersToAPIAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, creator_authority)
		 VALUES ('cj-op', 'operator-job', 1, 'cron', '0 * * * *', 'agent1', '{}', 'Operator')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	rec := httptest.NewRecorder()
	chiRouter("PUT", "/api/cron/jobs/{id}", UpdateCronJob(store, core.AuthorityPeer)).
		ServeHTTP(rec, httptest.NewRequest("PUT", "/api/cron/jobs/cj-op", strings.NewReader(`{"payload_json":"{}"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := routeStoredCreatorAuthority(t, store, "cj-op"); got != core.AuthorityPeer {
		t.Fatalf("Peer API update left an Operator job at %v; want Peer", got)
	}
}

// POST /api/cron/jobs/{id}/run hands the pipeline the job's stored creator authority, so the
// run-now path is capped exactly like the scheduled path.
func TestRunCronJobNow_PassesStoredCreatorAuthority(t *testing.T) {
	cases := []struct {
		name   string
		stored any // nil seeds a legacy NULL row
		want   core.AuthorityLevel
	}{
		{"peer", "Peer", core.AuthorityPeer},
		{"operator", "Operator", core.AuthorityOperator},
		{"legacy", nil, core.AuthoritySelfGenerated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testutil.TempStore(t)
			if _, err := store.ExecContext(bgCtx,
				`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, creator_authority)
				 VALUES ('cj-run', 'run-job', 1, 'cron', '0 * * * *', 'agent1', '{}', ?)`, tc.stored); err != nil {
				t.Fatalf("seed: %v", err)
			}
			var got pipeline.Input
			handler := RunCronJobNow(stubCronRunner{
				run: func(_ context.Context, _ pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
					got = input
					return &pipeline.Outcome{Content: "ok"}, nil
				},
			}, store, nil, "CronBot")
			rec := httptest.NewRecorder()
			chiRouter("POST", "/api/cron/jobs/{id}/run", handler).
				ServeHTTP(rec, httptest.NewRequest("POST", "/api/cron/jobs/cj-run/run", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			if got.CronCreatorAuthority == nil {
				t.Fatal("run-now passed no creator authority; the run resolves to an uncapped SelfGenerated")
			}
			if *got.CronCreatorAuthority != tc.want {
				t.Fatalf("run-now creator authority = %v, want %v", *got.CronCreatorAuthority, tc.want)
			}
		})
	}
}
