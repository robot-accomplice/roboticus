package tools

import (
	"testing"
	"time"
)

// TestResolveCronToolSchedule pins one-shot creation: a "run once" alias or an
// ISO timestamp becomes a ScheduleAt ("at") one-shot, while a cron expression stays
// recurring. The runaway began because the tool could ONLY create recurring cron
// jobs, so a one-time task became "* * * * *".
func TestResolveCronToolSchedule(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.UTC)
	wantNow := now.Format(time.RFC3339)

	for _, alias := range []string{"now", "once", "Immediately", "ASAP", "one-time"} {
		kind, expr, err := resolveCronToolSchedule(alias, now)
		if err != nil {
			t.Fatalf("%q: unexpected error %v", alias, err)
		}
		if kind != "at" {
			t.Errorf("%q -> kind %q, want 'at' (one-shot)", alias, kind)
		}
		if expr != wantNow {
			t.Errorf("%q -> expr %q, want %q", alias, expr, wantNow)
		}
	}

	if kind, _, err := resolveCronToolSchedule("2026-12-25T09:00:00Z", now); err != nil || kind != "at" {
		t.Errorf("ISO timestamp -> kind %q err %v, want 'at'", kind, err)
	}

	kind, expr, err := resolveCronToolSchedule("*/5 * * * *", now)
	if err != nil || kind != "cron" {
		t.Errorf("cron expr -> kind %q err %v, want 'cron'", kind, err)
	}
	if expr != "*/5 * * * *" {
		t.Errorf("cron expr passthrough = %q", expr)
	}

	if _, _, err := resolveCronToolSchedule("not a schedule", now); err == nil {
		t.Error("garbage schedule must error")
	}
}
