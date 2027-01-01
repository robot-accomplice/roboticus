package daemon

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
	"roboticus/internal/testutil"
)

// stoppingRunner changes the job's row while the run is in flight, the way an operator or the
// agent does when it disables or deletes a job mid-run.
type stoppingRunner struct {
	store *db.Store
	stmt  string
}

func (r *stoppingRunner) Run(ctx context.Context, _ pipeline.Config, _ pipeline.Input) (*pipeline.Outcome, error) {
	if _, err := r.store.ExecContext(ctx, r.stmt); err != nil {
		return nil, err
	}
	return &pipeline.Outcome{SessionID: "s1", Content: "nothing new found"}, nil
}

// A live job was disabled 1 minute into a 7-minute run (2026-12-08). The run still delivered
// "nothing found" 6 minutes later, after the user had asked for those messages to stop. A job that
// is disabled or deleted while it runs must not deliver.
func TestExecuteCronJob_JobStoppedDuringRunIsNotDelivered(t *testing.T) {
	for name, stmt := range map[string]string{
		"disabled": `UPDATE cron_jobs SET enabled = 0 WHERE id = 'job-1'`,
		"deleted":  `DELETE FROM cron_jobs WHERE id = 'job-1'`,
	} {
		t.Run(name, func(t *testing.T) {
			store := testutil.TempStore(t)
			if _, err := store.ExecContext(context.Background(),
				`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled)
				 VALUES ('job-1', 'watch', 'agent1', 'cron', '0 * * * *', '{"task":"x"}', 1)`); err != nil {
				t.Fatal(err)
			}
			cfg := core.DefaultConfig()
			d := &Daemon{cfg: &cfg, store: store, pipe: &stoppingRunner{store: store, stmt: stmt}}
			job := &schedule.CronJob{ID: "job-1", Name: "watch", AgentID: "agent1", PayloadJSON: `{"task":"x"}`,
				DeliveryMode: "push", DeliveryChannel: "telegram", DeliveryRecipient: "chat-1"}

			if err := d.executeCronJob(context.Background(), job); !errors.Is(err, schedule.ErrJobStopped) {
				t.Fatalf("err = %v, want ErrJobStopped", err)
			}
		})
	}
}
