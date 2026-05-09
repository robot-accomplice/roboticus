package admin

import (
	"strings"
	"testing"
)

func TestLogsCmd_NonRESTControlUnavailable(t *testing.T) {
	err := logsCmd.RunE(logsCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "non-REST") {
		t.Fatalf("logs error = %v, want non-REST unavailable", err)
	}
}
