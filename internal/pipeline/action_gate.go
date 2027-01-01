package pipeline

import "roboticus/internal/pipeline/tasksynth"

// ActionGateDecision is the result of MapPlannedAction — tells the pipeline
// whether to continue with standard inference or reroute.
type ActionGateDecision int

const (
	ActionGateContinue          ActionGateDecision = iota // Proceed with standard inference
	ActionGateDelegate                                    // Reroute to delegation path
	ActionGateSpecialistPropose                           // Propose specialist creation
)

// MapPlannedAction maps a PlannedAction + decomposition result into a gate decision.
// Matches Rust's map_planned_action(): integrates task synthesis with the
// decomposition gate to decide whether standard inference, delegation, or
// specialist creation is the right path.
//
// The decision is conservative: delegation/specialist only fires when both the
// planner AND the decomposition gate agree (or when the planner has high confidence
// and the decomposition gate didn't explicitly centralize).
func MapPlannedAction(synthesis tasksynth.TaskSynthesis, decomp *DecompositionResult) ActionGateDecision {
	kind := tasksynth.PlannedActionToKind(synthesis.PlannedAction)

	switch kind {
	case tasksynth.PlannedActionDelegateToSpecialist:
		// Planner wants delegation. Accept if decomp agrees or is at least not centralized.
		if decomp != nil && decomp.Decision == DecompDelegated {
			return ActionGateDelegate
		}
		// High-confidence planner overrides neutral decomposition.
		if synthesis.Confidence >= 0.7 && (decomp == nil || decomp.Decision != DecompCentralized) {
			return ActionGateDelegate
		}
		// Low-confidence planner: fall through to standard inference.
		return ActionGateContinue

	case tasksynth.PlannedActionComposeSubagent:
		// Subagent composition requires both planner confidence and capability gap.
		if synthesis.CapabilityFit < 0.3 && synthesis.Confidence >= 0.6 {
			return ActionGateSpecialistPropose
		}
		// If decomp explicitly proposed a specialist, honor it.
		if decomp != nil && decomp.Decision == DecompSpecialistProposal {
			return ActionGateSpecialistPropose
		}
		return ActionGateContinue

	default:
		// PlannedActionExecuteDirectly — always continue.
		return ActionGateContinue
	}
}
