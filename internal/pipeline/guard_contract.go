package pipeline

import "roboticus/internal/pipeline/guards"

func guardContractEventDetails(events []guards.GuardContractEvent, outcome string) []map[string]any {
	if len(events) == 0 {
		return nil
	}
	details := make([]map[string]any, 0, len(events))
	for _, event := range events {
		if outcome != "" {
			event.RecoveryOutcome = outcome
		}
		details = append(details, map[string]any{
			"contract_id":        event.ContractID,
			"contract_group":     event.ContractGroup,
			"phase":              event.Phase,
			"severity":           event.Severity,
			"precondition_state": event.PreconditionState,
			"violation_state":    event.ViolationState,
			"recovery_action":    event.RecoveryAction,
			"recovery_attempt":   event.RecoveryAttempt,
			"recovery_window":    event.RecoveryWindow,
			"recovery_outcome":   event.RecoveryOutcome,
			"confidence_effect":  event.ConfidenceEffect,
		})
	}
	return details
}

func guardContractEventStatus(events []guards.GuardContractEvent) string {
	for _, event := range events {
		if event.Severity == "hard" {
			return "error"
		}
	}
	return "warning"
}
