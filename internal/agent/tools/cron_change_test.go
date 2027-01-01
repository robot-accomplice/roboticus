package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// WHY THESE TESTS EXIST. A live instance (2026-12-08) was asked to watch a mailbox and "only message
// me if something new appears", then to check less often. The cron tool could only create and
// delete, and it could not ask the scheduler's existing silent mode to stay quiet on a miss. So the
// agent created a second job, left the first one running every 10 minutes, and every run of both
// sent "nothing found" to the user. A job's owner must be able to say "alert only on a hit" and to
// change a job in place.

type cronRow struct {
	count    int
	schedule string
	enabled  int
	silent   int
}

func readCronJobs(t *testing.T, tctx *Context) cronRow {
	t.Helper()
	var r cronRow
	if err := tctx.Store.QueryRowContext(context.Background(),
		`SELECT COUNT(*), COALESCE(MAX(schedule_expr), ''), COALESCE(MAX(enabled), 0), COALESCE(MAX(silent), 0) FROM cron_jobs`).
		Scan(&r.count, &r.schedule, &r.enabled, &r.silent); err != nil {
		t.Fatal(err)
	}
	return r
}

func cronContext(t *testing.T) *Context {
	t.Helper()
	return &Context{Store: testutil.TempStore(t), AgentID: "agent1", Channel: "telegram", RecipientID: "chat-1", Authority: core.AuthorityOperator}
}

func runCron(t *testing.T, tctx *Context, params string) string {
	t.Helper()
	res, err := (&CronTool{}).Execute(context.Background(), params, tctx)
	if err != nil {
		t.Fatalf("%s: %v", params, err)
	}
	return res.Output
}

func TestCronTool_CreateCanAlertOnlyOnAHit(t *testing.T) {
	tctx := cronContext(t)
	runCron(t, tctx, `{"action":"create","name":"watch","schedule":"0 * * * *","task":"check mail for invoices","silent":true}`)
	if got := readCronJobs(t, tctx); got.silent != 1 {
		t.Fatalf("a job created to alert only on a hit must be stored silent, got %+v", got)
	}
}

func TestCronTool_UpdateChangesTheJobInPlace(t *testing.T) {
	tctx := cronContext(t)
	runCron(t, tctx, `{"action":"create","name":"watch","schedule":"*/10 * * * *","task":"check mail for invoices"}`)
	out := runCron(t, tctx, `{"action":"update","id":"watch","schedule":"0 * * * *","silent":true}`)

	got := readCronJobs(t, tctx)
	if got.count != 1 || got.schedule != "0 * * * *" || got.silent != 1 || got.enabled != 1 {
		t.Fatalf("update must change the one job, not add one: %+v", got)
	}
	// The result reports the stored job, so the agent's reply rests on what is saved.
	if !strings.Contains(out, `"schedule":"0 * * * *"`) || !strings.Contains(out, `"silent":true`) {
		t.Fatalf("update must report the job as stored, got %s", out)
	}
}

func TestCronTool_UpdateCanPauseAJob(t *testing.T) {
	tctx := cronContext(t)
	runCron(t, tctx, `{"action":"create","name":"watch","schedule":"0 * * * *","task":"check mail for invoices"}`)
	runCron(t, tctx, `{"action":"update","id":"watch","enabled":false}`)
	if got := readCronJobs(t, tctx); got.enabled != 0 || got.count != 1 {
		t.Fatalf("update must pause the job and keep it, got %+v", got)
	}
}

// Two jobs can share a name (the live duplicate did). Changing "the" job by that name must not
// guess: it fails and lists the ids, so the agent picks one.
func TestCronTool_UpdateRefusesAnAmbiguousName(t *testing.T) {
	tctx := cronContext(t)
	runCron(t, tctx, `{"action":"create","name":"watch","schedule":"*/10 * * * *","task":"check mail for invoices"}`)
	runCron(t, tctx, `{"action":"create","name":"watch","schedule":"0 * * * *","task":"check mail for invoices hourly"}`)
	_, err := (&CronTool{}).Execute(context.Background(), `{"action":"update","id":"watch","enabled":false}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatalf("an ambiguous name must be refused with the matching ids, got %v", err)
	}
}

// A live instance (2026-12-08) tried to delete a job that had already run. The tool's raw DELETE
// hit the cron_runs foreign key and failed, so the agent created a second job beside the first.
// Delete must remove a job that has run history.
func TestCronTool_DeleteRemovesAJobThatHasRun(t *testing.T) {
	tctx := cronContext(t)
	runCron(t, tctx, `{"action":"create","name":"watch","schedule":"0 * * * *","task":"check mail for invoices"}`)
	if _, err := tctx.Store.ExecContext(context.Background(),
		`INSERT INTO cron_runs (job_id, status, duration_ms, timestamp) SELECT id, 'success', 1, 1 FROM cron_jobs`); err != nil {
		t.Fatal(err)
	}
	runCron(t, tctx, `{"action":"delete","id":"watch"}`)
	if got := readCronJobs(t, tctx); got.count != 0 {
		t.Fatalf("delete must remove a job that has run history, got %+v", got)
	}
}
