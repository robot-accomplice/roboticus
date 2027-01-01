package tools

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// The cron tool persists work that runs later. It records the authority of the turn that wrote
// the job, so a Peer-level turn (an allowlisted Discord member, an email sender) cannot schedule
// a payload that later runs at SelfGenerated with bash available.
func TestCronTool_CreateRecordsTurnAuthority(t *testing.T) {
	for _, authority := range []core.AuthorityLevel{core.AuthorityPeer, core.AuthorityOperator} {
		t.Run(authority.String(), func(t *testing.T) {
			store := testutil.TempStore(t)
			tctx := &Context{Store: store, AgentID: "agent1", Channel: "telegram", RecipientID: "chat-1", Authority: authority}
			if _, err := (&CronTool{}).Execute(context.Background(),
				`{"action":"create","name":"turn-job","schedule":"0 9 * * *","task":"run health check"}`, tctx); err != nil {
				t.Fatalf("create: %v", err)
			}
			var id string
			if err := store.QueryRowContext(context.Background(), `SELECT id FROM cron_jobs WHERE name = 'turn-job'`).Scan(&id); err != nil {
				t.Fatalf("job not stored: %v", err)
			}
			got, err := db.NewCronRepository(store).CreatorAuthority(context.Background(), id)
			if err != nil {
				t.Fatalf("read creator authority: %v", err)
			}
			if got != authority {
				t.Fatalf("cron tool recorded creator authority %v; want the turn's %v", got, authority)
			}
		})
	}
}
