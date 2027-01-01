// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"roboticus/internal/testutil"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// CronTool
// ---------------------------------------------------------------------------

func TestCronTool_Properties(t *testing.T) {
	tool := &CronTool{}
	if tool.Name() != "cron" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Description() == "" {
		t.Error("empty description")
	}
	if tool.Risk() != RiskCaution {
		t.Errorf("risk = %v", tool.Risk())
	}

	schema := tool.ParameterSchema()
	var parsed map[string]any
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("invalid schema JSON: %v", err)
	}
}

func TestCronTool_NoStore(t *testing.T) {
	tool := &CronTool{}
	_, err := tool.Execute(context.Background(), `{"action":"list"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "database store not available") {
		t.Errorf("expected store error, got: %v", err)
	}
}

func TestCronTool_InvalidJSON(t *testing.T) {
	tool := &CronTool{}
	_, err := tool.Execute(context.Background(), `{bad`, &Context{Store: testutil.TempStore(t)})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestCronTool_UnknownAction(t *testing.T) {
	tool := &CronTool{}
	_, err := tool.Execute(context.Background(), `{"action":"unknown"}`, &Context{Store: testutil.TempStore(t)})
	if err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Errorf("expected unknown action error, got: %v", err)
	}
}

func TestCronTool_ListEmpty(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	result, err := tool.Execute(context.Background(), `{"action":"list"}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output != "No cron jobs found." {
		t.Errorf("output = %q", result.Output)
	}
}

func TestCronTool_CreateAndList(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	// Channel supplied so the output-generating create is deliverable; this test
	// verifies create+list, not the no-delivery rejection.
	tctx := &Context{Store: store, AgentID: "agent1", Channel: "telegram", RecipientID: "chat-1"}

	// Create
	result, err := tool.Execute(context.Background(),
		`{"action":"create","name":"daily-check","schedule":"0 9 * * *","task":"run health check"}`, tctx)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(result.Output, "daily-check") {
		t.Errorf("output = %q", result.Output)
	}
	if !strings.Contains(result.Output, `task="run health check"`) {
		t.Errorf("create output should contain task proof, got: %q", result.Output)
	}

	// List
	result, err = tool.Execute(context.Background(), `{"action":"list"}`, tctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(result.Output, "daily-check") {
		t.Errorf("list should contain job name, got: %q", result.Output)
	}
	if !strings.Contains(result.Output, "run health check") {
		t.Errorf("list should contain job task payload, got: %q", result.Output)
	}
	// Execution status must be present so the agent reports run history instead
	// of confabulating "scheduled, therefore working". A just-created job has
	// never run.
	if !strings.Contains(result.Output, `"last_run":"never"`) {
		t.Errorf("list must expose last_run=never for an unrun job, got: %q", result.Output)
	}
	if !strings.Contains(result.Output, `"last_status":"never_run"`) {
		t.Errorf("list must expose last_status=never_run for an unrun job, got: %q", result.Output)
	}
}

func TestCronTool_CreatePersistsDeliveryRecipientFromReplyTarget(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	tctx := &Context{
		Store:       store,
		AgentID:     "agent1",
		Channel:     "telegram",
		RecipientID: "chat-123",
	}

	_, err := tool.Execute(context.Background(),
		`{"action":"create","name":"daily-check","schedule":"0 9 * * *","task":"run health check"}`, tctx)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	var mode, channel, recipient string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(delivery_mode, ''), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, '')
		   FROM cron_jobs WHERE name = 'daily-check'`).Scan(&mode, &channel, &recipient); err != nil {
		t.Fatalf("select cron job: %v", err)
	}
	if mode != "push" || channel != "telegram" || recipient != "chat-123" {
		t.Fatalf("delivery = %s/%s/%s, want push/telegram/chat-123", mode, channel, recipient)
	}
}

func TestCronTool_CreateDerivesNameFromTask(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	// A delivery channel is supplied so the create reaches the store: this test
	// verifies name derivation, not delivery. An output-generating job with no
	// channel is now rejected at the shared write seam (see
	// TestCronTool_CreateRejectsUndeliverableOutputJob).
	tctx := &Context{Store: store, AgentID: "agent1", Channel: "telegram", RecipientID: "chat-1"}

	result, err := tool.Execute(context.Background(),
		`{"action":"create","schedule":"*/5 * * * *","task":"Run every 5 minutes"}`, tctx)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(result.Output, `"run-every-5-minutes"`) {
		t.Fatalf("output should include derived job name, got: %q", result.Output)
	}
}

// TestCronTool_CreateChannelLessJobReportsBlocker pins that the agent tool does
// NOT silently persist an undeliverable output job: with no session channel (an
// autonomous turn) the create is rejected, the tool returns that error (which the
// agent loop surfaces as an honest "I need a delivery channel" answer), and
// nothing is written. When the agent IS in a channel conversation, delivery
// defaults to that channel and the create succeeds — so this only changes the
// no-channel case from silent-drop to honest blocker.
func TestCronTool_CreateChannelLessJobReportsBlocker(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	tctx := &Context{Store: store, AgentID: "agent1"} // no Channel/RecipientID

	_, err := tool.Execute(context.Background(),
		`{"action":"create","name":"daily-check","schedule":"0 9 * * *","task":"run health check"}`, tctx)
	if err == nil {
		t.Fatal("expected an undeliverable output job to be rejected, got nil")
	}
	if !strings.Contains(err.Error(), "delivery") {
		t.Fatalf("error should explain the missing delivery channel, got: %v", err)
	}

	var count int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM cron_jobs WHERE name = 'daily-check'`).Scan(&count); err != nil {
		t.Fatalf("count cron jobs: %v", err)
	}
	if count != 0 {
		t.Fatalf("undeliverable job must not be persisted, found %d row(s)", count)
	}
}

func TestCronTool_CreateNormalizesMisplacedMinuteCadence(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	// Channel supplied so the deliverable create reaches the store; this test
	// verifies cadence normalization, not delivery.
	tctx := &Context{Store: store, AgentID: "agent1", Channel: "telegram", RecipientID: "chat-1"}

	for _, schedule := range []string{"* * * * */5", "* * */5 * *"} {
		result, err := tool.Execute(context.Background(),
			fmt.Sprintf(`{"action":"create","name":"quiet ticker","schedule":%q,"task":"record tick"}`, schedule), tctx)
		if err != nil {
			t.Fatalf("create with misplaced cadence %q: %v", schedule, err)
		}
		if !strings.Contains(result.Output, "schedule=*/5 * * * *") {
			t.Fatalf("expected canonical every-five-minutes schedule for %q, got: %s", schedule, result.Output)
		}
	}
}

func TestCronTool_CreateRejectsInvalidSchedule(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	tctx := &Context{Store: store, AgentID: "agent1"}

	_, err := tool.Execute(context.Background(),
		`{"action":"create","name":"daily-check","schedule":"not a cron","task":"run health check"}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "invalid cron expression") {
		t.Fatalf("expected invalid cron expression error, got: %v", err)
	}
}

// The per-action requirements live in the property descriptions, and Execute enforces
// them. A top-level allOf never reached OpenAI-compatible models: the provider
// normalizer strips it. The context budget still charged its bytes (about 86 tokens on
// the loyd 16k EA route), and memory yielded to cover them.
func TestCronTool_ParameterSchemaRequiresCreatePayload(t *testing.T) {
	tool := &CronTool{}
	schema := string(tool.ParameterSchema())
	var top struct {
		AllOf      json.RawMessage `json:"allOf"`
		Properties map[string]struct {
			Type        string `json:"type"`
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tool.ParameterSchema(), &top); err != nil {
		t.Fatal(err)
	}
	if len(top.AllOf) > 0 {
		t.Fatal("cron schema has a top-level allOf: the wire drops it, but the budget charges for it")
	}
	for field, wantPrefix := range map[string]string{
		"schedule": "Required for create.",
		"task":     "Required for create.",
		"id":       "Required for update/run/delete.",
	} {
		prop, ok := top.Properties[field]
		if !ok {
			t.Fatalf("cron schema missing property %q", field)
		}
		if prop.Type != "string" {
			t.Fatalf("cron schema property %q type = %q, want string", field, prop.Type)
		}
		if !strings.HasPrefix(prop.Description, wantPrefix) {
			t.Fatalf("cron schema property %q description = %q, want prefix %q", field, prop.Description, wantPrefix)
		}
	}
	for _, want := range []string{
		"History returns recent run evidence",
		"immediate scheduler pickup",
		"ask for missing create inputs before calling",
	} {
		if !strings.Contains(schema+"\n"+tool.Description(), want) {
			t.Fatalf("cron schema/description missing %q:\n%s\n%s", want, schema, tool.Description())
		}
	}
}

func TestCronTool_AcceptsSubcommandAlias(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	tctx := &Context{Store: store, AgentID: "agent1"}

	result, err := tool.Execute(context.Background(), `{"subcommand":"list"}`, tctx)
	if err != nil {
		t.Fatalf("list with subcommand alias: %v", err)
	}
	if result.Output != "No cron jobs found." {
		t.Fatalf("output = %q", result.Output)
	}
}

func TestCronTool_HistoryReturnsRunEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
		 VALUES ('cron-history-1', 'morning-brief', 1, 'cron', '0 8 * * *', 'agent1', '{}')`); err != nil {
		t.Fatalf("insert cron job: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_runs (id, job_id, status, duration_ms, error_msg, timestamp)
		 VALUES ('run-history-1', 'cron-history-1', 'success', 42, '', unixepoch('2026-05-08T06:00:00Z') * 1000)`); err != nil {
		t.Fatalf("insert cron run: %v", err)
	}

	tool := &CronTool{}
	result, err := tool.Execute(context.Background(), `{"action":"history","limit":5}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	for _, want := range []string{"run-history-1", "cron-history-1", "success"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("history output missing %q: %s", want, result.Output)
		}
	}
}

func TestCronTool_RunQueuesImmediateSchedulerPickup(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, next_run_at, retry_count)
		 VALUES ('cron-run-1', 'missed-brief', 1, 'cron', '0 8 * * *', 'agent1', '{}', unixepoch('2099-01-01T00:00:00Z') * 1000, 2)`); err != nil {
		t.Fatalf("insert cron job: %v", err)
	}

	tool := &CronTool{}
	result, err := tool.Execute(context.Background(), `{"action":"run","id":"missed-brief"}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(result.Output, "immediate scheduler pickup") {
		t.Fatalf("run output should be explicit queue evidence, got: %s", result.Output)
	}

	var nextRun int64
	var retryCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT next_run_at, retry_count FROM cron_jobs WHERE id = 'cron-run-1'`).Scan(&nextRun, &retryCount); err != nil {
		t.Fatalf("select cron job: %v", err)
	}
	if retryCount != 0 {
		t.Fatalf("retry_count = %d, want 0", retryCount)
	}
	if nextRun == 0 || time.UnixMilli(nextRun).After(time.Now().Add(time.Minute)) {
		t.Fatalf("next_run_at = %d, want immediate timestamp", nextRun)
	}
}

func TestCronTool_CreateValidation(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	tctx := &Context{Store: store, AgentID: "agent1"}

	tests := []struct {
		name   string
		params string
		errMsg string
	}{
		{"missing schedule", `{"action":"create","name":"j","task":"t"}`, "schedule is required"},
		{"missing task", `{"action":"create","name":"j","schedule":"* * * * *"}`, "task is required"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tool.Execute(context.Background(), tc.params, tctx)
			if err == nil || !strings.Contains(err.Error(), tc.errMsg) {
				t.Errorf("expected %q error, got: %v", tc.errMsg, err)
			}
		})
	}
}

func TestCronTool_Delete(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	// Channel supplied so the output-generating create is deliverable; this test
	// verifies delete, not the no-delivery rejection.
	tctx := &Context{Store: store, AgentID: "agent1", Channel: "telegram", RecipientID: "chat-1"}

	// Create then delete
	if _, err := tool.Execute(context.Background(),
		`{"action":"create","name":"temp-job","schedule":"0 0 * * *","task":"cleanup"}`, tctx); err != nil {
		t.Fatalf("create: %v", err)
	}

	result, err := tool.Execute(context.Background(), `{"action":"delete","id":"temp-job"}`, tctx)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !strings.Contains(result.Output, "Deleted") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestCronTool_DeleteNotFound(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	tctx := &Context{Store: store}

	result, err := tool.Execute(context.Background(), `{"action":"delete","id":"nonexistent"}`, tctx)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !strings.Contains(result.Output, "No cron job found") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestCronTool_DeleteMissingID(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CronTool{}
	_, err := tool.Execute(context.Background(), `{"action":"delete","id":""}`, &Context{Store: store})
	if err == nil || !strings.Contains(err.Error(), "id is required") {
		t.Errorf("expected id required error, got: %v", err)
	}
}
