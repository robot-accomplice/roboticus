package models

import (
	"strings"
	"testing"
)

func TestCircuitResetCmd_NonRESTControlUnavailable(t *testing.T) {
	err := circuitResetCmd.RunE(circuitResetCmd, []string{"anthropic"})
	if err == nil || !strings.Contains(err.Error(), "non-REST") {
		t.Fatalf("circuit reset error = %v, want non-REST unavailable", err)
	}
}

func TestCircuitStatusCmd_NonRESTControlUnavailable(t *testing.T) {
	err := circuitStatusCmd.RunE(circuitStatusCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "non-REST") {
		t.Fatalf("circuit status error = %v, want non-REST unavailable", err)
	}
}
