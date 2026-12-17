// Code organization: config-change authority/notification warning helpers,
// split from config_service.go (~500-line cap).

package core

import (
	"fmt"
	"reflect"
	"strings"
)

func authorityWarningsFromConfigChange(before AgencyConfig, after AgencyConfig) []string {
	if reflect.DeepEqual(before, after) {
		return nil
	}
	var warnings []string
	if !before.Enabled && after.Enabled {
		warnings = append(warnings, "agency.enabled=true turns on proactive runtime agency and requires an authority-control surface")
	}
	if before.Paused && !after.Paused {
		warnings = append(warnings, "agency.paused=false resumes unasked agency actions and requires an authority-control surface")
	}
	if levelRank(after.AgencyLevel, agencyLevelRanks()) > levelRank(before.AgencyLevel, agencyLevelRanks()) {
		warnings = append(warnings, fmt.Sprintf("agency.agency_level increases from %s to %s and requires an authority-control surface", before.AgencyLevel, after.AgencyLevel))
	}
	if levelRank(after.AutonomyLevel, autonomyLevelRanks()) > levelRank(before.AutonomyLevel, autonomyLevelRanks()) {
		warnings = append(warnings, fmt.Sprintf("agency.autonomy_level increases from %s to %s and requires an authority-control surface", before.AutonomyLevel, after.AutonomyLevel))
	}
	if after.MaxConcurrentTasks > before.MaxConcurrentTasks {
		warnings = append(warnings, fmt.Sprintf("agency.max_concurrent_tasks increases from %d to %d and requires an authority-control surface", before.MaxConcurrentTasks, after.MaxConcurrentTasks))
	}
	if after.CloudTokenDailyLimit > before.CloudTokenDailyLimit {
		if before.CloudTokenDailyLimit == 0 {
			// 0 -> N ENABLES autonomous cloud spend. The default (0) keeps agency on the
			// free local route with no cloud fallback; this turns on real-money autonomous
			// charges, so the warning is COST-focused (educate, don't forbid).
			warnings = append(warnings, fmt.Sprintf("agency.cloud_token_daily_limit %d -> %d ENABLES AUTONOMOUS CLOUD SPEND: the agency will make PAID cloud API calls on its own (up to ~%d tokens/day, repeating every agency cadence) -- this costs REAL MONEY with no per-call confirmation. The default (0) keeps agency on the free local route. Confirm only if you accept recurring autonomous cloud charges.", before.CloudTokenDailyLimit, after.CloudTokenDailyLimit, after.CloudTokenDailyLimit))
		} else {
			warnings = append(warnings, fmt.Sprintf("agency.cloud_token_daily_limit raises the autonomous cloud-spend cap from %d to %d tokens/day -- the agency may make MORE paid cloud calls on its own, increasing real-money spend per day.", before.CloudTokenDailyLimit, after.CloudTokenDailyLimit))
		}
	}
	if before.CadenceMinutes > 0 && after.CadenceMinutes > 0 && after.CadenceMinutes < before.CadenceMinutes {
		warnings = append(warnings, fmt.Sprintf("agency.cadence_minutes decreases from %d to %d and requires an authority-control surface", before.CadenceMinutes, after.CadenceMinutes))
	}
	if hasNewString(after.AllowedScopes, before.AllowedScopes) {
		warnings = append(warnings, "agency.allowed_scopes expands the runtime agency inspection surface and requires an authority-control surface")
	}
	if hasNewString(after.AllowedActionClasses, before.AllowedActionClasses) {
		warnings = append(warnings, "agency.allowed_action_classes expands the runtime agency action surface and requires an authority-control surface")
	}
	if notificationRank(after.NotificationPolicy) > notificationRank(before.NotificationPolicy) {
		warnings = append(warnings, fmt.Sprintf("agency.notification_policy changes from %s to %s and reduces operator visibility", before.NotificationPolicy, after.NotificationPolicy))
	}
	return warnings
}

func agencyLevelRanks() map[string]int {
	return map[string]int{
		AgencyLevelDisabled:     0,
		AgencyLevelConservative: 1,
		AgencyLevelBalanced:     2,
		AgencyLevelProactive:    3,
		AgencyLevelAggressive:   4,
	}
}

func autonomyLevelRanks() map[string]int {
	return map[string]int{
		AutonomyLevelAlwaysAsk:             0,
		AutonomyLevelAskForWrites:          1,
		AutonomyLevelAskForSensitive:       2,
		AutonomyLevelAskOnPolicyEscalation: 3,
		AutonomyLevelNeverAsk:              4,
	}
}

func levelRank(level string, ranks map[string]int) int {
	if rank, ok := ranks[level]; ok {
		return rank
	}
	return -1
}

func notificationRank(policy string) int {
	switch policy {
	case AgencyNotificationEveryAction:
		return 0
	case AgencyNotificationSummaryOnly:
		return 1
	case AgencyNotificationSilentAudit:
		return 2
	default:
		return -1
	}
}

func hasNewString(after []string, before []string) bool {
	seen := map[string]bool{}
	for _, value := range before {
		seen[strings.TrimSpace(value)] = true
	}
	for _, value := range after {
		if !seen[strings.TrimSpace(value)] {
			return true
		}
	}
	return false
}
