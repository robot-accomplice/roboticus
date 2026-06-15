package cronstate

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
)

func newValidationStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/cron.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestCreateJobRecord_NormalizesUnregisteredAgent covers rule 3: a cron job
// created with an unregistered or sentinel "default" agent_id is normalized to
// the configured agent, so the revived scheduler runs it as the real agent
// instead of a non-existent one (the production health-check-hourly defect:
// agent_id 'default' rather than the configured agent).
func TestCreateJobRecord_NormalizesUnregisteredAgent(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()

	for _, agentID := range []string{"default", "", "ghost-agent"} {
		id, err := CreateJobRecord(ctx, store, JobCreate{
			Name:              "health-check-" + agentID,
			ScheduleKind:      "cron",
			ScheduleExpr:      "0 * * * *",
			AgentID:           agentID,
			PayloadJSON:       `{"task":"Run the hourly health check"}`,
			DeliveryMode:      "push",
			DeliveryChannel:   "telegram",
			DeliveryRecipient: "123",
			ConfiguredAgentID: "duncan",
		})
		if err != nil {
			t.Fatalf("agent_id %q should normalize, got error: %v", agentID, err)
		}
		var stored string
		if err := store.QueryRowContext(ctx, `SELECT agent_id FROM cron_jobs WHERE id = ?`, id).Scan(&stored); err != nil {
			t.Fatalf("read back agent_id: %v", err)
		}
		if stored != "duncan" {
			t.Errorf("agent_id %q normalized to %q, want the configured agent %q", agentID, stored, "duncan")
		}
	}
}

// TestCreateJobRecord_RejectsOutputWithoutDelivery covers rule 1 through the
// orchestration seam: an output-generating job with delivery_mode='none' is
// rejected so its report cannot be silently dropped.
func TestCreateJobRecord_RejectsOutputWithoutDelivery(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()

	_, err := CreateJobRecord(ctx, store, JobCreate{
		Name:              "daily_security_briefing",
		ScheduleKind:      "cron",
		ScheduleExpr:      "0 6 * * *",
		AgentID:           "duncan",
		PayloadJSON:       `{"task":"Generate the daily security briefing"}`,
		DeliveryMode:      "none",
		ConfiguredAgentID: "duncan",
	})
	if err == nil {
		t.Fatal("output job with delivery_mode='none' must be rejected (delivery is required on every surface)")
	}
}

// TestCreateJobRecord_RejectsOutputWithoutDelivery_EveryPath pins that the
// delivery requirement is enforced unconditionally — there is no lenient
// "agent path" that may persist an undeliverable output job. A delivery-less
// output job is rejected regardless of caller; the agent/pipeline callers surface
// that rejection honestly rather than crashing the turn.
func TestCreateJobRecord_RejectsOutputWithoutDelivery_EveryPath(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()

	_, err := CreateJobRecord(ctx, store, JobCreate{
		Name:              "quiet_ticker",
		ScheduleKind:      "cron",
		ScheduleExpr:      "*/5 * * * *",
		AgentID:           "duncan",
		PayloadJSON:       `{"task":"record tick"}`,
		DeliveryMode:      "none",
		ConfiguredAgentID: "duncan",
	})
	if err == nil {
		t.Fatal("a channel-less output job must be rejected on every path (no silent drop)")
	}

	// The same job WITH a delivery channel is accepted.
	id, err := CreateJobRecord(ctx, store, JobCreate{
		Name:              "quiet_ticker",
		ScheduleKind:      "cron",
		ScheduleExpr:      "*/5 * * * *",
		AgentID:           "duncan",
		PayloadJSON:       `{"task":"record tick"}`,
		DeliveryMode:      "push",
		DeliveryChannel:   "discord",
		DeliveryRecipient: "ops",
		ConfiguredAgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("output job WITH a delivery channel must be accepted, got %v", err)
	}
	if id == "" {
		t.Fatal("expected a created job id")
	}
}

// TestCreateJobRecord_RejectsNoopBriefing covers rule 2: a noop action on an
// output-generating (briefing) job is forbidden, since it runs on schedule but
// performs no work and produces no report.
func TestCreateJobRecord_RejectsNoopBriefing(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()

	_, err := CreateJobRecord(ctx, store, JobCreate{
		Name:              "news_threat_monitor",
		ScheduleKind:      "cron",
		ScheduleExpr:      "0 6 * * *",
		AgentID:           "duncan",
		PayloadJSON:       `{"action":"noop","task":"Monitor cybersecurity news and write a report"}`,
		DeliveryMode:      "push",
		DeliveryChannel:   "telegram",
		DeliveryRecipient: "123",
		ConfiguredAgentID: "duncan",
	})
	if err == nil {
		t.Fatal("noop action on a briefing job must be forbidden")
	}
}

// TestCreateJobRecord_WellFormedPasses is the positive case: a job with a real
// task, a registered agent, and a push delivery target is created.
func TestCreateJobRecord_WellFormedPasses(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()

	id, err := CreateJobRecord(ctx, store, JobCreate{
		Name:              "daily_security_briefing",
		ScheduleKind:      "cron",
		ScheduleExpr:      "0 6 * * *",
		AgentID:           "duncan",
		PayloadJSON:       `{"task":"Generate the daily security briefing"}`,
		DeliveryMode:      "push",
		DeliveryChannel:   "telegram",
		DeliveryRecipient: "123",
		ConfiguredAgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("well-formed job rejected: %v", err)
	}
	if strings.TrimSpace(id) == "" {
		t.Fatal("expected a job id for a well-formed create")
	}
}
