package tools

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
)

func TestCronTool_UpdateDeliverHereSwitchesDeliveryToCurrentChat(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "cron.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	jobID, err := cronstate.CreateJobRecord(ctx, store, cronstate.JobCreate{
		Name:              "book-reminder",
		ScheduleKind:      "cron",
		ScheduleExpr:      "0 9 * * *",
		AgentID:           "duncan",
		PayloadJSON:       `{"task":"send book review reminder"}`,
		DeliveryMode:      "push",
		DeliveryChannel:   "email",
		DeliveryRecipient: "jon@example.com",
		CreatorAuthority:  core.AuthorityOperator,
	})
	if err != nil {
		t.Fatalf("seed cron job: %v", err)
	}

	tool := &CronTool{}
	_, err = tool.Execute(ctx, `{"action":"update","id":"book-reminder","deliver_here":true}`, &Context{
		Store:       store,
		AgentID:     "duncan",
		Channel:     "telegram",
		RecipientID: "123456789",
		Authority:   core.AuthorityOperator,
	})
	if err != nil {
		t.Fatalf("update deliver_here failed: %v", err)
	}

	var mode, ch, recip string
	if err := store.QueryRowContext(ctx,
		`SELECT delivery_mode, delivery_channel, delivery_recipient FROM cron_jobs WHERE id = ?`, jobID,
	).Scan(&mode, &ch, &recip); err != nil {
		t.Fatalf("query updated job: %v", err)
	}
	if mode != "push" || ch != "telegram" || recip != "123456789" {
		t.Fatalf("delivery = (%q, %q, %q), want (push, telegram, 123456789)", mode, ch, recip)
	}

	// Refuses deliver_here when the turn has no active chat channel/recipient.
	_, err = tool.Execute(ctx, `{"action":"update","id":"book-reminder","deliver_here":true}`, &Context{
		Store:     store,
		AgentID:   "duncan",
		Authority: core.AuthorityOperator,
	})
	if err == nil {
		t.Fatal("expected error when deliver_here is called without active channel/recipient")
	}
}
