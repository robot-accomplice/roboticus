package db

import (
	"context"
	"testing"
)

func TestCreateJob_RejectsInertNoopPayload(t *testing.T) {
	s := openTestStore(t)
	r := NewCronRepository(s)
	ctx := context.Background()

	err := r.CreateJob(ctx, "id1", "news", "", "cron", "0 6 * * *", nil, "duncan",
		`{"action":"noop","task":"Monitor cybersecurity news and write a report"}`, "none", "", "")
	if err == nil {
		t.Fatal("expected an inert action:noop payload to be rejected")
	}

	// A job with a real task action is accepted.
	if err := r.CreateJob(ctx, "id2", "briefing", "", "cron", "0 8 * * *", nil, "duncan",
		`{"task":"Generate the daily security briefing"}`, "push", "telegram", "123"); err != nil {
		t.Fatalf("valid job rejected: %v", err)
	}
}

func TestValidateCronJobWriteInput_Noop(t *testing.T) {
	if err := validateCronJobWriteInput(`{"action":"noop","task":"x"}`, "push"); err == nil {
		t.Fatal("noop must be rejected")
	}
	if err := validateCronJobWriteInput(`{"action":"NoOp","task":"x"}`, "push"); err == nil {
		t.Fatal("noop is case-insensitive")
	}
	for _, ok := range []string{``, `{"task":"x"}`, `{"action":"agent_task","task":"x"}`} {
		if err := validateCronJobWriteInput(ok, "push"); err != nil {
			t.Fatalf("payload %q should pass with a delivery channel, got %v", ok, err)
		}
	}
	if err := validateCronJobWriteInput(`not json`, "push"); err != nil {
		t.Fatalf("non-JSON payload should pass shape guards, got %v", err)
	}
}

// TestValidateCronJobWriteInput_OutputWithoutDelivery covers rule 1: a job whose
// payload generates user-facing output (a non-empty task fed to the agent
// pipeline, producing deliverable content) must not be created with
// delivery_mode='none', or its report is silently dropped — the production
// missing-reports defect (daily_security_briefing / news_threat_monitor carried
// delivery_mode='none').
func TestValidateCronJobWriteInput_OutputWithoutDelivery(t *testing.T) {
	for _, mode := range []string{"none", ""} {
		err := validateCronJobWriteInput(`{"task":"Generate the daily security briefing"}`, mode)
		if err == nil {
			t.Fatalf("output-generating job with delivery_mode=%q must be rejected", mode)
		}
	}
	// A job that produces no user-facing output (no task) is allowed to have no
	// delivery target — it is a side-effect-only job.
	if err := validateCronJobWriteInput(`{}`, "none"); err != nil {
		t.Fatalf("side-effect-only job with no delivery should pass, got %v", err)
	}
	// The same output-generating job WITH a push delivery target passes.
	if err := validateCronJobWriteInput(`{"task":"Generate the daily security briefing"}`, "push"); err != nil {
		t.Fatalf("output-generating job with delivery should pass, got %v", err)
	}
}
