// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
package pipeline

import (
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func toolPriorityForPolicy(name string, policy TurnEnvelopePolicy) int {
	switch policy.ToolProfile {
	case ToolProfileFocusedDelegation:
		return toolPriorityFocusedDelegation(name)
	case ToolProfileFocusedAuthoring:
		return toolPriorityFocusedAuthoring(name)
	case ToolProfileFocusedAnalysisAuthoring:
		return toolPriorityFocusedAnalysisAuthoring(name, policy)
	case ToolProfileFocusedSourceCode:
		return toolPriorityFocusedSourceCode(name)
	case ToolProfileFocusedScheduling:
		return toolPriorityFocusedScheduling(name)
	case ToolProfileFocusedWebRead:
		return toolPriorityFocusedWebRead(name)
	case ToolProfileFocusedMemoryAction:
		return toolPriorityFocusedMemoryAction(name)
	case ToolProfileFocusedInspection:
		return toolPriorityFocusedInspection(name)
	case ToolProfileFocusedToolDemonstration:
		return toolPriorityFocusedToolDemonstration(name)
	}
	if policy.RequireArtifactWrite {
		return toolPriorityRequireArtifactWrite(name)
	}
	return 0
}

func toolPriorityFocusedDelegation(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationDelegation:
		return 0
	case agenttools.OperationTaskInspection:
		return 1
	case agenttools.OperationCapabilityInventory:
		return 2
	case agenttools.OperationRuntimeContextRead:
		return 3
	case agenttools.OperationMemoryRead:
		return 4
	default:
		return 5
	}
}

func toolPriorityFocusedAuthoring(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationArtifactWrite:
		return 0
	case agenttools.OperationArtifactRead:
		return 1
	case agenttools.OperationRuntimeContextRead:
		return 2
	case agenttools.OperationMemoryRead:
		return 3
	case agenttools.OperationWorkspaceInspect:
		return 4
	case agenttools.OperationExecution:
		return 5
	case agenttools.OperationTaskInspection:
		return 6
	case agenttools.OperationCapabilityInventory:
		return 7
	case agenttools.OperationDelegation:
		return 8
	case agenttools.OperationAuthorityWrite:
		return 9
	default:
		return 10
	}
}

func toolPriorityFocusedAnalysisAuthoring(name string, policy TurnEnvelopePolicy) int {
	switch strings.TrimSpace(strings.ToLower(name)) {
	case "inventory_projects":
		return 0
	case "list_directory":
		return 1
	case "bash":
		if !policy.RequireArtifactWrite {
			return 2
		}
	case "search_files", "glob_files":
		if !policy.RequireArtifactWrite {
			return 3
		}
		return 2
	}
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationWebRead:
		return 3
	case agenttools.OperationArtifactWrite:
		if !policy.RequireArtifactWrite {
			return 5
		}
		return 4
	case agenttools.OperationArtifactRead:
		if !policy.RequireArtifactWrite {
			return 4
		}
		return 5
	case agenttools.OperationRuntimeContextRead:
		return 6
	case agenttools.OperationMemoryRead:
		return 7
	default:
		return 8
	}
}

func toolPriorityFocusedSourceCode(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationArtifactRead:
		return 0
	case agenttools.OperationWorkspaceInspect:
		return 1
	case agenttools.OperationArtifactWrite:
		return 2
	case agenttools.OperationRuntimeContextRead:
		return 3
	case agenttools.OperationExecution:
		return 4
	case agenttools.OperationMemoryRead:
		return 5
	default:
		return 6
	}
}

func toolPriorityFocusedScheduling(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationScheduling:
		return 0
	case agenttools.OperationRuntimeContextRead:
		return 1
	case agenttools.OperationTaskInspection:
		return 2
	case agenttools.OperationCapabilityInventory:
		return 3
	case agenttools.OperationMemoryRead:
		return 4
	default:
		return 5
	}
}

func toolPriorityFocusedWebRead(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationWebRead:
		return 0
	case agenttools.OperationMemoryRead:
		return 1
	default:
		return 2
	}
}

func toolPriorityFocusedMemoryAction(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationMemoryRead:
		return 0
	case agenttools.OperationRuntimeContextRead:
		return 1
	case agenttools.OperationTaskInspection:
		return 2
	case agenttools.OperationCapabilityInventory:
		return 3
	case agenttools.OperationWorkspaceInspect:
		return 4
	case agenttools.OperationInspection:
		return 5
	default:
		return 6
	}
}

func toolPriorityFocusedInspection(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationWorkspaceInspect:
		return 0
	case agenttools.OperationArtifactRead:
		return 1
	case agenttools.OperationRuntimeContextRead:
		return 2
	case agenttools.OperationMemoryRead:
		return 3
	default:
		return 4
	}
}

func toolPriorityFocusedToolDemonstration(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationWorkspaceInspect:
		return 0
	case agenttools.OperationArtifactRead, agenttools.OperationDataRead, agenttools.OperationWebRead:
		return 1
	case agenttools.OperationInspection:
		return 2
	case agenttools.OperationRuntimeContextRead:
		return 3
	default:
		return 5
	}
}

func toolPriorityRequireArtifactWrite(name string) int {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationArtifactWrite:
		return 0
	case agenttools.OperationRuntimeContextRead, agenttools.OperationWorkspaceInspect,
		agenttools.OperationCapabilityInventory, agenttools.OperationTaskInspection,
		agenttools.OperationInspection:
		return 1
	case agenttools.OperationExecution:
		return 2
	case agenttools.OperationMemoryRead:
		return 3
	case agenttools.OperationDelegation:
		return 4
	case agenttools.OperationAuthorityWrite:
		return 5
	default:
		return 6
	}
}

func toolProfileForTurn(requireArtifactWrite, allowAuthorityMutation bool) ToolProfile {
	if requireArtifactWrite && !allowAuthorityMutation {
		return ToolProfileFocusedAuthoring
	}
	return ToolProfileDefault
}

func toolAllowedForPolicy(name string, policy TurnEnvelopePolicy) bool {
	switch policy.ToolProfile {
	case ToolProfileFocusedSourceCode:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationArtifactRead, agenttools.OperationWorkspaceInspect,
			agenttools.OperationArtifactWrite, agenttools.OperationRuntimeContextRead,
			agenttools.OperationExecution,
			agenttools.OperationDataRead:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedAnalysisAuthoring:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect, agenttools.OperationArtifactRead,
			agenttools.OperationArtifactWrite, agenttools.OperationRuntimeContextRead,
			agenttools.OperationExecution,
			agenttools.OperationDataRead, agenttools.OperationWebRead,
			agenttools.OperationCapabilityInventory, agenttools.OperationInspection:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedAuthoring:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationArtifactWrite, agenttools.OperationArtifactRead,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationDataRead, agenttools.OperationDataWrite:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedInspection:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect, agenttools.OperationArtifactRead,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationDataRead, agenttools.OperationWebRead,
			agenttools.OperationInspection, agenttools.OperationCapabilityInventory,
			agenttools.OperationTaskInspection:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedScheduling:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationScheduling, agenttools.OperationRuntimeContextRead,
			agenttools.OperationTaskInspection,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationDelegation:
			return true
		default:
			return false
		}
	case ToolProfileFocusedWebRead:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWebRead:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedDelegation:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationDelegation,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationTaskInspection,
			agenttools.OperationRuntimeContextRead:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedMemoryAction:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationMemoryRead,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationTaskInspection,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationWorkspaceInspect,
			agenttools.OperationInspection:
			return true
		default:
			return false
		}
	case ToolProfileFocusedToolDemonstration:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect,
			agenttools.OperationArtifactRead,
			agenttools.OperationDataRead,
			agenttools.OperationWebRead,
			agenttools.OperationInspection,
			agenttools.OperationRuntimeContextRead:
			return true
		default:
			return false
		}
	default:
		return true
	}
}
