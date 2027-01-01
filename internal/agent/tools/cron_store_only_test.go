package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

func TestCronTool_CreateFromNoChannelTurn(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	noChannelCtx := &Context{
		AgentID: "default",
		Store:   store,
		Channel: "benchmark",
	}

	// 1. silent=true succeeds as a store-only job with no deliverable channel.
	res, err := tool.Execute(context.Background(), `{"action":"create","name":"hourly-health","schedule":"0 * * * *","task":"Run a health check and store the results","silent":true}`, noChannelCtx)
	if err != nil {
		t.Fatalf("expected silent=true store-only cron create to succeed, got: %v", err)
	}
	if !strings.Contains(res.Output, "silent=true") {
		t.Fatalf("unexpected cron create output: %q", res.Output)
	}

	// 2. silent=false fails without asking for a schema-absent delivery channel/recipient parameter.
	_, err = tool.Execute(context.Background(), `{"action":"create","name":"hourly-health-loud","schedule":"0 * * * *","task":"Run a health check and report the results","silent":false}`, noChannelCtx)
	if err == nil {
		t.Fatal("expected silent=false cron create without channel to fail")
	}
	if strings.Contains(err.Error(), "give it a delivery channel and recipient") {
		t.Fatalf("error must not ask for schema-absent delivery parameters: %v", err)
	}
	if !strings.Contains(err.Error(), "silent=true") {
		t.Fatalf("error should guide model to silent=true: %v", err)
	}
}

func TestRequiresReplayProtectionForCall_CronReadOnlyActionsExempt(t *testing.T) {
	if RequiresReplayProtectionForCall("cron", `{"action":"list"}`) {
		t.Fatal("cron list must not require replay protection")
	}
	if RequiresReplayProtectionForCall("cron", `{"action":"history"}`) {
		t.Fatal("cron history must not require replay protection")
	}
	if !RequiresReplayProtectionForCall("cron", `{"action":"create","schedule":"0 * * * *","task":"check"}`) {
		t.Fatal("cron create must still require replay protection")
	}
}
