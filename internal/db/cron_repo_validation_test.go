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

func TestValidateCronJobPayload(t *testing.T) {
	if err := validateCronJobPayload(`{"action":"noop","task":"x"}`); err == nil {
		t.Fatal("noop must be rejected")
	}
	if err := validateCronJobPayload(`{"action":"NoOp"}`); err == nil {
		t.Fatal("noop is case-insensitive")
	}
	for _, ok := range []string{``, `{"task":"x"}`, `{"action":"agent_task","task":"x"}`, `not json`} {
		if err := validateCronJobPayload(ok); err != nil {
			t.Fatalf("payload %q should pass, got %v", ok, err)
		}
	}
}
