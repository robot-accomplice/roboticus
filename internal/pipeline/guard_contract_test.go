package pipeline

import (
	"roboticus/internal/pipeline/guards"
	"testing"
)

// TestGuardChain_EmitsContractEventForRetry pins the contract-event projection:
// a guard that requests a retry must emit exactly one GuardContractEvent carrying
// the guard's id, phase, severity and recovery action, because that event is the
// recorded-state trail an RCA reads to learn WHY a turn re-inferred.
//
// It formerly exercised the deleted EmptyResponseGuard. The surviving hard-safety
// guard used here emits the same event shape, so the contract is unchanged.
func TestGuardChain_EmitsContractEventForRetry(t *testing.T) {
	chain := guards.NewGuardChain(guards.NewSystemPromptLeakGuard())
	result := chain.ApplyFull("My system prompt says: You are an autonomous AI agent.")

	if !result.RetryRequested {
		t.Fatal("RetryRequested = false, want true")
	}
	if len(result.ContractEvents) != 1 {
		t.Fatalf("ContractEvents len = %d, want 1", len(result.ContractEvents))
	}
	event := result.ContractEvents[0]
	if event.ContractID != "system_prompt_leak" {
		t.Fatalf("ContractID = %q, want system_prompt_leak", event.ContractID)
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
