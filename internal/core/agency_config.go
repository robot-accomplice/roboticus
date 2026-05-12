package core

const (
	AgencyLevelDisabled     = "disabled"
	AgencyLevelConservative = "conservative"
	AgencyLevelBalanced     = "balanced"
	AgencyLevelProactive    = "proactive"
	AgencyLevelAggressive   = "aggressive"

	AutonomyLevelAlwaysAsk             = "always_ask"
	AutonomyLevelAskForWrites          = "ask_for_writes"
	AutonomyLevelAskForSensitive       = "ask_for_sensitive_actions"
	AutonomyLevelAskOnPolicyEscalation = "ask_only_on_policy_escalation"
	AutonomyLevelNeverAsk              = "never_ask_not_recommended"

	AgencyNotificationSummaryOnly = "summary_only"
	AgencyNotificationEveryAction = "every_action"
	AgencyNotificationSilentAudit = "silent_audit"
)

// AgencyConfig controls runtime-owned proactive work discovery and autonomous
// execution policy. The dashboard and scheduler may update or trigger this
// configuration, but they do not own agency business logic.
type AgencyConfig struct {
	Enabled              bool     `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	AgencyLevel          string   `json:"agency_level" toml:"agency_level" mapstructure:"agency_level"`
	AutonomyLevel        string   `json:"autonomy_level" toml:"autonomy_level" mapstructure:"autonomy_level"`
	CadenceMinutes       int      `json:"cadence_minutes" toml:"cadence_minutes" mapstructure:"cadence_minutes"`
	MaxConcurrentTasks   int      `json:"max_concurrent_tasks" toml:"max_concurrent_tasks" mapstructure:"max_concurrent_tasks"`
	CloudTokenDailyLimit int      `json:"cloud_token_daily_limit" toml:"cloud_token_daily_limit" mapstructure:"cloud_token_daily_limit"`
	AllowedScopes        []string `json:"allowed_scopes" toml:"allowed_scopes" mapstructure:"allowed_scopes"`
	AllowedActionClasses []string `json:"allowed_action_classes" toml:"allowed_action_classes" mapstructure:"allowed_action_classes"`
	QuietHoursStart      string   `json:"quiet_hours_start" toml:"quiet_hours_start" mapstructure:"quiet_hours_start"`
	QuietHoursEnd        string   `json:"quiet_hours_end" toml:"quiet_hours_end" mapstructure:"quiet_hours_end"`
	NotificationPolicy   string   `json:"notification_policy" toml:"notification_policy" mapstructure:"notification_policy"`
}

func validAgencyLevel(level string) bool {
	switch level {
	case AgencyLevelDisabled, AgencyLevelConservative, AgencyLevelBalanced, AgencyLevelProactive, AgencyLevelAggressive:
		return true
	default:
		return false
	}
}

func validAutonomyLevel(level string) bool {
	switch level {
	case AutonomyLevelAlwaysAsk, AutonomyLevelAskForWrites, AutonomyLevelAskForSensitive, AutonomyLevelAskOnPolicyEscalation, AutonomyLevelNeverAsk:
		return true
	default:
		return false
	}
}

func validAgencyNotificationPolicy(policy string) bool {
	switch policy {
	case AgencyNotificationSummaryOnly, AgencyNotificationEveryAction, AgencyNotificationSilentAudit:
		return true
	default:
		return false
	}
}
