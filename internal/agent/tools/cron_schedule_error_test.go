package tools

import (
	"strings"
	"testing"
	"time"
)

func TestCronTool_MissingScheduleErrorIncludesExample(t *testing.T) {
	if _, _, err := resolveCronToolSchedule("", time.Now()); err == nil {
		t.Fatal("expected error for missing schedule in resolveCronToolSchedule")
	} else if !strings.Contains(err.Error(), "0 * * * *") {
		t.Fatalf("resolveCronToolSchedule error must include a concrete cron example, got: %v", err)
	}

	if _, err := validateCronToolSchedule(""); err == nil {
		t.Fatal("expected error for missing schedule in validateCronToolSchedule")
	} else if !strings.Contains(err.Error(), "0 * * * *") {
		t.Fatalf("validateCronToolSchedule error must include a concrete cron example, got: %v", err)
	}
}
