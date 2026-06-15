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
	if err := validateCronJobWriteInput(`{"action":"noop","task":"x"}`); err == nil {
		t.Fatal("noop must be rejected")
	}
	if err := validateCronJobWriteInput(`{"action":"NoOp","task":"x"}`); err == nil {
		t.Fatal("noop is case-insensitive")
	}
	for _, ok := range []string{``, `{"task":"x"}`, `{"action":"agent_task","task":"x"}`} {
		if err := validateCronJobWriteInput(ok); err != nil {
			t.Fatalf("payload %q should pass, got %v", ok, err)
		}
	}
	if err := validateCronJobWriteInput(`not json`); err != nil {
		t.Fatalf("non-JSON payload should pass shape guards, got %v", err)
	}
}

// TestValidateCronJobWriteInput_DeliveryIsSurfaceConditional pins that the shared
// db write floor is delivery-AGNOSTIC: an output-generating job with no delivery
// is NOT rejected here (the delivery requirement is surface-conditional and lives
// in cronstate.CreateJobRecord, gated on JobCreate.RequireDelivery). This is the
// fix for the over-broad reject that crashed agent/pipeline-created side-effect
// jobs. The noop invariant (TestValidateCronJobWriteInput_Noop) remains here.
func TestValidateCronJobWriteInput_DeliveryIsSurfaceConditional(t *testing.T) {
	if err := validateCronJobWriteInput(`{"task":"Generate the daily security briefing"}`); err != nil {
		t.Fatalf("the db floor must not reject a delivery-less output job (delivery is surface-conditional), got %v", err)
	}
	if !CronPayloadGeneratesOutput(`{"task":"x"}`) {
		t.Fatal("a non-empty task generates output")
	}
	if CronPayloadGeneratesOutput(`{}`) {
		t.Fatal("an empty payload (side-effect-only) generates no output")
	}
}
