package pipeline

import "testing"

func TestGuardChain_EmitsContractEventForRetry(t *testing.T) {
	chain := NewGuardChain(&EmptyResponseGuard{})
	result := chain.ApplyFull("")

	if !result.RetryRequested {
		t.Fatal("RetryRequested = false, want true")
	}
	if len(result.ContractEvents) != 1 {
		t.Fatalf("ContractEvents len = %d, want 1", len(result.ContractEvents))
	}
	event := result.ContractEvents[0]
	if event.ContractID != "empty_response" {
		t.Fatalf("ContractID = %q, want empty_response", event.ContractID)
	}
	if event.Phase != "reflect" {
		t.Fatalf("Phase = %q, want reflect", event.Phase)
	}
	if event.Severity != "hard" {
		t.Fatalf("Severity = %q, want hard", event.Severity)
	}
	if event.RecoveryAction != "retry" {
		t.Fatalf("RecoveryAction = %q, want retry", event.RecoveryAction)
	}
	if event.ConfidenceEffect != "-1" {
		t.Fatalf("ConfidenceEffect = %q, want -1", event.ConfidenceEffect)
	}
}
