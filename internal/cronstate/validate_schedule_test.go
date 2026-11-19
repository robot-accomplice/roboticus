package cronstate

import (
	"context"
	"errors"
	"testing"
)

// The worker runs whatever schedule is stored. A schedule it cannot parse never runs, and an
// interval below MinIntervalMs starts a model turn every tick and starves the host. Every
// create surface (operator API, agent tool, app install) must reject both at the door.
func TestCreateJobRecord_ValidatesSchedule(t *testing.T) {
	ms := func(v int64) *int64 { return &v }
	cases := []struct {
		name    string
		kind    string
		expr    string
		everyMs *int64
		ok      bool
	}{
		{"interval without every_ms", "interval", "", nil, false},
		{"interval below the floor", "interval", "", ms(1000), false},
		{"interval at fifteen minutes", "interval", "", ms(900_000), true},
		{"unknown kind", "weekly", "mon", nil, false},
		{"at time not RFC3339", "at", "tomorrow 9am", nil, false},
		{"at time RFC3339", "at", "2027-01-02T09:00:00Z", nil, true},
		{"bad cron expression", "cron", "every tuesday", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newValidationStore(t)
			_, err := CreateJobRecord(context.Background(), store, JobCreate{
				Name: "job", ScheduleKind: tc.kind, ScheduleExpr: tc.expr, ScheduleEveryMs: tc.everyMs,
				ConfiguredAgentID: "duncan",
			})
			if tc.ok && err != nil {
				t.Fatalf("valid schedule rejected: %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrInvalidJob) {
				t.Fatalf("invalid schedule must fail with ErrInvalidJob, got %v", err)
			}
		})
	}
}
