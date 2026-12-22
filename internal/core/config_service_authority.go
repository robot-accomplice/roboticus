// Code organization: config-change authority/notification warning helpers,
// split from config_service.go (~500-line cap).

package core

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
)

func authorityWarningsFromConfigChange(before AgencyConfig, after AgencyConfig) []string {
	if reflect.DeepEqual(before, after) {
		return nil
	}
	var warnings []string
	warnings = append(warnings, agencyActivationWarnings(before, after)...)
	warnings = append(warnings, agencyOutreachWarnings(before, after)...)
	warnings = append(warnings, agencyScopeAndBudgetWarnings(before, after)...)
	return warnings
}

func agencyActivationWarnings(before, after AgencyConfig) []string {
	var warnings []string
	if !before.Enabled && after.Enabled {
		warnings = append(warnings, "agency.enabled=true turns on proactive runtime agency and requires an authority-control surface")
	}
	if before.Paused && !after.Paused {
		warnings = append(warnings, "agency.paused=false resumes unasked agency actions and requires an authority-control surface")
	}
	if !before.EarnedAutonomy.Enabled && after.EarnedAutonomy.Enabled {
		warnings = append(warnings, "agency.earned_autonomy.enabled=true lets the agent ask to act alone in classes you often confirm and requires an authority-control surface")
	}
	if after.EarnedAutonomy.MinDecisions < before.EarnedAutonomy.MinDecisions ||
		after.EarnedAutonomy.MinAcceptanceRate < before.EarnedAutonomy.MinAcceptanceRate ||
		after.EarnedAutonomy.WindowDays < before.EarnedAutonomy.WindowDays {
		warnings = append(warnings, "agency.earned_autonomy thresholds lowered: the agent can ask for grants sooner; requires an authority-control surface")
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
	return warnings
}

func agencyOutreachWarnings(before, after AgencyConfig) []string {
	var warnings []string
	if !before.Outreach.Enabled && after.Outreach.Enabled {
		warnings = append(warnings, "agency.outreach.enabled=true lets the agent message the operator unasked and requires an authority-control surface")
	}
	if hasNewString(after.Outreach.Platforms, before.Outreach.Platforms) || (len(before.Outreach.Platforms) > 0 && len(after.Outreach.Platforms) == 0) {
		warnings = append(warnings, "agency.outreach.platforms adds channels for unasked messages and requires an authority-control surface")
	}
	if quietHoursShrink(before, after) {
		warnings = append(warnings, "agency.quiet_hours change opens minutes that were quiet, so unasked messages can arrive then; it requires an authority-control surface")
	}
	if after.Outreach.MaxPerDay > before.Outreach.MaxPerDay {
		warnings = append(warnings, fmt.Sprintf("agency.outreach.max_per_day increases from %d to %d and requires an authority-control surface", before.Outreach.MaxPerDay, after.Outreach.MaxPerDay))
	}
	if after.Outreach.MinIntervalMinutes < before.Outreach.MinIntervalMinutes {
		warnings = append(warnings, fmt.Sprintf("agency.outreach.min_interval_minutes decreases from %d to %d and requires an authority-control surface", before.Outreach.MinIntervalMinutes, after.Outreach.MinIntervalMinutes))
	}
	return warnings
}

func agencyScopeAndBudgetWarnings(before, after AgencyConfig) []string {
	var warnings []string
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
	if after.CloudCostDailyLimit > before.CloudCostDailyLimit {
		if before.CloudCostDailyLimit == 0 {
			warnings = append(warnings, fmt.Sprintf("agency.cloud_cost_daily_limit $%.2f -> $%.2f ENABLES AUTONOMOUS CLOUD SPEND: the agency may make PAID cloud API calls on its own up to $%.2f per window with no per-call confirmation. Confirm only if you accept recurring autonomous cloud charges.", before.CloudCostDailyLimit, after.CloudCostDailyLimit, after.CloudCostDailyLimit))
		} else {
			warnings = append(warnings, fmt.Sprintf("agency.cloud_cost_daily_limit raises the autonomous cloud-spend cap from $%.2f to $%.2f per window -- the agency may spend MORE real money on cloud calls on its own.", before.CloudCostDailyLimit, after.CloudCostDailyLimit))
		}
	}
	if before.CloudBudgetWindowHours > 0 && after.CloudBudgetWindowHours > 0 && after.CloudBudgetWindowHours < before.CloudBudgetWindowHours {
		warnings = append(warnings, fmt.Sprintf("agency.cloud_budget_window_hours decreases from %d to %d hours, resetting the autonomous cloud-spend window faster and requiring an authority-control surface", before.CloudBudgetWindowHours, after.CloudBudgetWindowHours))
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

// quietHoursShrink reports whether any minute that was quiet before is not quiet after. An
// unparsable side counts as no window, so a broken edit cannot open hours silently.
func quietHoursShrink(before, after AgencyConfig) bool {
	b, _ := ParseQuietHours(before.QuietHoursStart, before.QuietHoursEnd)
	a, _ := ParseQuietHours(after.QuietHoursStart, after.QuietHoursEnd)
	if !b.Set {
		return false
	}
	for m := 0; m < minutesPerDay; m++ {
		if b.containsMinute(m) && !a.containsMinute(m) {
			return true
		}
	}
	return false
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

// authoritySurface is the config outside agency whose change alters what may act without the
// operator: security (who holds authority, filesystem and network limits), approvals (which calls
// wait for a person), wallet (what may spend) and the API key (who may reach the API). Only an
// operator surface may change it (ConfigPatchOptions.AllowAuthorityMutation); set_config never can.
//
// Each section is held as its JSON, so a snapshot taken before a merge shares no map with the
// merged config.
func authoritySurface(c Config) map[string]string {
	sections := map[string]any{
		"security":       c.Security,
		"approvals":      c.Approvals,
		"wallet":         c.Wallet,
		"server.api_key": c.Server.APIKey,
	}
	out := make(map[string]string, len(sections))
	for name, v := range sections {
		out[name] = canonicalSection(v)
	}
	return out
}

// canonicalSection is v as JSON with every null, empty list and empty table removed: a nil and an
// empty list configure the same thing, and a TOML round trip turns one into the other. Every
// scalar stays, so a changed value always shows. An unreadable value differs from any other.
func canonicalSection(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "unreadable: " + err.Error()
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		return "unreadable: " + err.Error()
	}
	b, err = json.Marshal(dropEmpty(tree))
	if err != nil {
		return "unreadable: " + err.Error()
	}
	return string(b)
}

func dropEmpty(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range t {
			if e = dropEmpty(e); e != nil {
				out[k] = e
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		var out []any
		for _, e := range t {
			out = append(out, dropEmpty(e))
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return v
	}
}

// authoritySurfaceWarnings names each authority section that differs between two snapshots.
func authoritySurfaceWarnings(before, after map[string]string) []string {
	var warnings []string
	for name, v := range after {
		if before[name] != v {
			warnings = append(warnings, name+" changes and requires an authority-control surface")
		}
	}
	sort.Strings(warnings)
	return warnings
}

// authorityCheck returns the authority error of a change, or nil when opts allow it. An agency
// change needs AllowAuthorityMutation. A change of the authority surface alone needs
// AllowAuthorityMutation or AllowAuthoritySurface, and its error is Confirmable.
func authorityCheck(before, after Config, beforeSurface map[string]string, opts ConfigPatchOptions) error {
	agency := authorityWarningsFromConfigChange(before.Agency, after.Agency)
	surface := authoritySurfaceWarnings(beforeSurface, authoritySurface(after))
	if opts.AllowAuthorityMutation || (len(agency) == 0 && (len(surface) == 0 || opts.AllowAuthoritySurface)) {
		return nil
	}
	return &AuthorityConfigChangeError{Warnings: append(agency, surface...), Confirmable: len(agency) == 0}
}

// authorityCheckRawAtPath compares the file at path with the raw content that replaces it.
// Both are read the same way, from DefaultConfig: a key removed from the file takes its default,
// which is the value the daemon will run on. A missing file is the defaults.
func authorityCheckRawAtPath(path string, content []byte, opts ConfigPatchOptions) error {
	dir := instanceDirForConfigPath(path)
	after, err := safeUnmarshalConfigForDir(content, dir)
	if err != nil {
		return &AuthorityConfigChangeError{Warnings: []string{"the new config cannot be read, so its authority change is unknown"}}
	}
	before := DefaultConfigForDir(dir)
	if old, readErr := os.ReadFile(path); readErr == nil {
		if before, err = safeUnmarshalConfigForDir(old, dir); err != nil {
			return &AuthorityConfigChangeError{Warnings: []string{"the current config cannot be read, so the authority change is unknown"}}
		}
	}
	// The loader heals aliases and expands "~" in paths (security.allowed_paths, wallet.path). A
	// config written back from a loaded one carries those forms, so both sides get them first.
	for _, c := range []*Config{&before, &after} {
		c.HealAliases()
		c.NormalizePaths()
	}
	return authorityCheck(before, after, authoritySurface(before), opts)
}
