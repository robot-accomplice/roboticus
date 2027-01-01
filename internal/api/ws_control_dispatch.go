// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"encoding/json"
	"strings"
)

func handleWebSocketControl(ctx context.Context, deps WSHandlerDeps, data json.RawMessage) ServerMessage {
	var cmd ControlCommand
	if err := json.Unmarshal(data, &cmd); err != nil {
		return controlError("control.error", wsErrInvalidRequest, "invalid control payload", nil)
	}
	switch strings.TrimSpace(cmd.Command) {
	case controlAgencyConfigPatch:
		return handleAgencyConfigControl(ctx, deps, cmd)
	case controlConfigPatch:
		return handleConfigPatchControl(ctx, deps, cmd)
	case controlConfigRawUpdate:
		return handleConfigRawUpdateControl(deps, cmd)
	case controlKeystoreUnlock:
		return handleKeystoreUnlockControl(deps, cmd)
	case controlProviderKeySet:
		return handleProviderKeySetControl(deps, cmd)
	case controlProviderKeyDelete:
		return handleProviderKeyDeleteControl(deps, cmd)
	case controlWalletKeyImport:
		return handleWalletKeyImportControl(deps, cmd)
	case controlChannelTest:
		return handleChannelTestControl(deps, cmd)
	case controlChannelTestCancel:
		return handleChannelTestCancelControl(deps, cmd)
	case controlDeadLetterReplay:
		return handleDeadLetterReplayControl(ctx, deps, cmd)
	case controlMCPCatalogList:
		return handleMCPCatalogListControl(ctx, deps, cmd)
	case controlMCPServerTest:
		return handleMCPServerTestControl(ctx, deps, cmd)
	case controlMCPToolsRefresh:
		return handleMCPToolsRefreshControl(ctx, deps, cmd)
	case controlBreakerReset:
		return handleBreakerResetControl(deps, cmd)
	case controlBreakerOpen:
		return handleBreakerOpenControl(deps, cmd)
	case controlRoutingProfileSet:
		return handleRoutingProfileSetControl(ctx, deps, cmd)
	case controlRosterModelPatch:
		return handleRosterModelControl(ctx, deps, cmd)
	case controlProvisionEmbedder:
		return handleProvisionEmbedderControl(ctx, deps, cmd)
	case controlRuntimeQuiesce:
		return handleRuntimeQuiesceControl(ctx, deps, cmd)
	case controlRuntimeResume:
		return handleRuntimeResumeControl(deps, cmd)
	case controlEyesOpen:
		return handleEyesOpenControl(deps, cmd)
	case controlVisionFaceRemember:
		return handleVisionFaceRememberControl(ctx, deps, cmd)
	case controlVisionFaceList:
		return handleVisionFaceListControl(deps, cmd)
	case controlVisionFaceForget:
		return handleVisionFaceForgetControl(deps, cmd)
	case controlLocalChatHostSet:
		return handleLocalChatHostSetControl(ctx, deps, cmd)
	case controlLocalChatHostDisable:
		return handleLocalChatHostDisableControl(ctx, deps, cmd)
	case controlModelSetOrder:
		return handleModelSetOrderControl(ctx, deps, cmd)
	case controlComparisonRunExercise:
		return handleComparisonRunExerciseControl(deps, cmd)
	case controlCatalogSearch:
		return handleCatalogSearchControl(ctx, deps, cmd)
	case controlCatalogFiles:
		return handleCatalogFilesControl(ctx, deps, cmd)
	case controlCatalogInstall:
		return handleCatalogInstallControl(ctx, deps, cmd)
	case controlCatalogInstallCancel:
		return handleCatalogInstallCancelControl(cmd)
	case controlDBMaintenance:
		return handleDBMaintenanceControl(ctx, deps, cmd)
	case controlDBReset:
		return handleDBResetControl(ctx, deps, cmd)
	case controlRBACSnapshot:
		return handleRBACSnapshotControl(ctx, deps, cmd)
	case controlRBACGrant:
		return handleRBACGrantControl(ctx, deps, cmd)
	case controlRBACRolePolicySet:
		return handleRBACRolePolicySetControl(ctx, deps, cmd)
	case controlRBACUserRemove:
		return handleRBACUserRemoveControl(ctx, deps, cmd)
	case controlMemoryClustersList:
		return handleMemoryClustersListControl(ctx, deps, cmd)
	case controlMemoryReviewList:
		return handleMemoryReviewListControl(ctx, deps, cmd)
	case controlMemoryReviewApprove:
		return handleMemoryReviewApproveControl(ctx, deps, cmd)
	case controlMemoryReviewReject:
		return handleMemoryReviewRejectControl(ctx, deps, cmd)
	case controlAgencyBoundsSnapshot:
		return handleAgencyBoundsSnapshotControl(ctx, deps, cmd)
	case controlAgencyBoundsSave:
		return handleAgencyBoundsSaveControl(ctx, deps, cmd)
	case controlAgencyIdeaDecide:
		return handleAgencyIdeaDecideControl(ctx, deps, cmd)
	case controlAgencyDecisionAnswer:
		return handleAgencyDecisionAnswerControl(ctx, deps, cmd)
	case controlAgencyGrantAnswer:
		return handleAgencyGrantAnswerControl(ctx, deps, cmd)
	case controlAgencyRuleAnswer:
		return handleAgencyRuleAnswerControl(ctx, deps, cmd)
	case controlAgencyGrantRevoke:
		return handleAgencyGrantRevokeControl(ctx, deps, cmd)
	case controlApprovalDecide:
		return handleApprovalDecideControl(ctx, deps, cmd)
	case controlMCPOAuthStart:
		return handleMCPOAuthStartControl(ctx, deps, cmd)
	case controlPluginInstall:
		return handlePluginInstallControl(ctx, deps, cmd)
	case controlAppInstall:
		return handleAppInstallControl(ctx, deps, cmd)
	case controlSkillsReload:
		return handleSkillsReloadControl(ctx, deps, cmd)
	case controlSkillInstall:
		return handleSkillInstallControl(ctx, deps, cmd)
	case controlSkillActivate:
		return handleSkillActivateControl(ctx, deps, cmd)
	case controlSkillUpdate:
		return handleSkillUpdateControl(ctx, deps, cmd)
	case controlSkillSourceRead:
		return handleSkillSourceReadControl(ctx, deps, cmd)
	case controlSkillSourceUpdate:
		return handleSkillSourceUpdateControl(ctx, deps, cmd)
	case controlSkillToggle:
		return handleSkillToggleControl(ctx, deps, cmd)
	case controlSkillDelete:
		return handleSkillDeleteControl(ctx, deps, cmd)
	case controlThemeInstall:
		return handleThemeInstallControl(ctx, deps, cmd)
	case controlThemeUninstall:
		return handleThemeUninstallControl(ctx, deps, cmd)
	case controlSubagentCreate:
		return handleSubagentCreateControl(ctx, deps, cmd)
	case controlSubagentUpdate:
		return handleSubagentUpdateControl(ctx, deps, cmd)
	case controlSubagentToggle:
		return handleSubagentToggleControl(ctx, deps, cmd)
	case controlSubagentDelete:
		return handleSubagentDeleteControl(ctx, deps, cmd)
	case controlSessionsCreate:
		return handleSessionsCreateControl(ctx, deps, cmd)
	case controlSessionsDetail:
		return handleSessionsDetailControl(ctx, deps, cmd)
	case controlSessionsArchive:
		return handleSessionsArchiveControl(ctx, deps, cmd)
	case controlSessionsDelete:
		return handleSessionsDeleteControl(ctx, deps, cmd)
	case controlTurnDetail:
		return handleTurnDetailControl(ctx, deps, cmd)
	case controlTurnDiagnostics:
		return handleTurnDiagnosticsControl(ctx, deps, cmd)
	case controlTurnFeedback:
		return handleTurnFeedbackControl(ctx, deps, cmd)
	case controlTurnAnalyze:
		return handleTurnAnalyzeControl(ctx, deps, cmd)
	case controlRecommendations:
		return handleRecommendationsGenerateControl(ctx, deps, cmd)
	case controlServiceTask:
		return handleServiceTaskTransitionControl(ctx, deps, cmd)
	case controlCronCreate:
		return handleCronCreateControl(ctx, deps, cmd)
	case controlCronUpdate:
		return handleCronUpdateControl(ctx, deps, cmd)
	case controlCronDelete:
		return handleCronDeleteControl(ctx, deps, cmd)
	case controlCronRun:
		return handleCronRunControl(ctx, deps, cmd)
	case controlAgentMessageSend:
		return handleAgentMessageControl(ctx, deps, cmd)
	default:
		return controlError("control.error", "unknown_command", "unknown control command", nil)
	}
}
