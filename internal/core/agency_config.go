package core

import (
	"fmt"
	"strings"
	"time"
)

// KnownAgencyScopes is the authoritative set of agency scopes a provider can
// serve. It is the single source of truth for config validation: each scope is
// gated by a provider's contains(cfg.AllowedScopes, "<scope>") check
// (internal/agency scheduler_provider.go, task_provider.go, memory_provider.go).
// A scope absent from this set governs nothing, so an AllowedScopes entry
// outside it is a typo that silently disables proactive work — validation
// rejects it. A future "vault" scope extends this set by one line.
//
// "relationship" gates the dormant-contact provider (proactive episodic recall).
// It is OFF by default: present here so AllowedScopes validates it and the
// provider/policy gate on it, but NOT in DefaultConfig's AllowedScopes — the
// operator opts in, because surfacing personal-relationship suggestions is a
// privacy-sensitive default-off behavior.
//
// "vault" gates the vault provider (proactive episodic recall, "your vault is my
// map"): it connects a live open loop to a related Obsidian note. Like
// "relationship" it is OFF by default — present here so AllowedScopes validates it
// and the provider/policy gate on it, but NOT in DefaultConfig's AllowedScopes —
// because surfacing vault contents is opt-in.
var KnownAgencyScopes = []string{"scheduler", "tasks", "memory", "relationship", "vault"}

// KnownAgencyActionClasses is the authoritative set of action classes the
// providers emit: the read-only analysis classes (observe/summarize/diagnose),
// queue_scheduler_job, and propose_idea. It is the single source of truth for
// config validation — an AllowedActionClasses entry outside it is accepted-but-
// meaningless and gives false assurance, so validation rejects it. Membership
// does NOT imply an executor exists: queue_scheduler_job and propose_idea are
// known, emittable classes with no executor and are degraded to propose_only at
// classification (agency.HasExecutor, the D4 gate).
var KnownAgencyActionClasses = []string{"observe", "summarize", "diagnose", "queue_scheduler_job", "propose_idea"}

// IsKnownAgencyScope / IsKnownAgencyActionClass back config validation against
// the authoritative sets above (case-insensitive, trimmed).
func IsKnownAgencyScope(scope string) bool { return containsAgencyFold(KnownAgencyScopes, scope) }

func IsKnownAgencyActionClass(class string) bool {
	return containsAgencyFold(KnownAgencyActionClasses, class)
}

func containsAgencyFold(values []string, needle string) bool {
	needle = strings.TrimSpace(needle)
	for _, v := range values {
		if strings.EqualFold(v, needle) {
			return true
		}
	}
	return false
}

const (
	DefaultAgencyCloudBudgetWindowHours = 24
	DefaultAgencyMaxExecutionTurns      = 8
	DefaultAgencyReadOnlyMaxTurns       = 4
	DefaultAgencyMaxDiagnoseAttempts    = 1
)

// AgencyLevel constants.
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
	// Enabled enables proactive-work discovery + autonomous exec.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// Paused halts all unasked agency actions without erasing configured level or bounds.
	Paused bool `json:"paused" toml:"paused" mapstructure:"paused"`
	// AgencyLevel is proactivity level.
	AgencyLevel string `json:"agency_level" toml:"agency_level" mapstructure:"agency_level"`
	// AutonomyLevel is autonomy/approval posture.
	AutonomyLevel string `json:"autonomy_level" toml:"autonomy_level" mapstructure:"autonomy_level"`
	// CadenceMinutes is agency loop cadence.
	CadenceMinutes int `json:"cadence_minutes" toml:"cadence_minutes" mapstructure:"cadence_minutes"`
	// MaxConcurrentTasks is max concurrent agency tasks.
	MaxConcurrentTasks int `json:"max_concurrent_tasks" toml:"max_concurrent_tasks" mapstructure:"max_concurrent_tasks"`
	// MaxExecutionTurns caps ReAct loop iterations per autonomous agency execution turn
	// (0 = auto DefaultAgencyMaxExecutionTurns; negative = inherit agent.autonomy_max_react_turns).
	MaxExecutionTurns int `json:"max_execution_turns" toml:"max_execution_turns" mapstructure:"max_execution_turns"`
	// CloudTokenDailyLimit is the per-window paid-cloud token cap for agency turns.
	// When both cloud_token_daily_limit and cloud_cost_daily_limit are 0 (default),
	// agency runs on local models only and refuses cloud fallback.
	CloudTokenDailyLimit int `json:"cloud_token_daily_limit" toml:"cloud_token_daily_limit" mapstructure:"cloud_token_daily_limit"`
	// CloudCostDailyLimit is the per-window paid-cloud spend cap in USD for agency turns.
	// 0 imposes no separate USD ceiling (when both token and cost limits are 0, cloud fallback is refused).
	CloudCostDailyLimit float64 `json:"cloud_cost_daily_limit" toml:"cloud_cost_daily_limit" mapstructure:"cloud_cost_daily_limit"`
	// CloudBudgetWindowHours is the rolling window in hours for agency cloud token and cost caps.
	// 0 defaults to 24 hours.
	CloudBudgetWindowHours int `json:"cloud_budget_window_hours" toml:"cloud_budget_window_hours" mapstructure:"cloud_budget_window_hours"`
	// AllowedScopes is enabled provider scopes. `relationship`/`vault` valid but off by default. (each validated)
	AllowedScopes []string `json:"allowed_scopes" toml:"allowed_scopes" mapstructure:"allowed_scopes"`
	// AllowedActionClasses is emittable action classes; `queue_scheduler_job` has no executor (degraded to propose_only). (each validated)
	AllowedActionClasses []string `json:"allowed_action_classes" toml:"allowed_action_classes" mapstructure:"allowed_action_classes"`
	// QuietHoursStart is quiet-hours start. (with end)
	QuietHoursStart string `json:"quiet_hours_start" toml:"quiet_hours_start" mapstructure:"quiet_hours_start"`
	// Candidate attempt budget (v1.1.1). Recorded production basis: with no
	// per-candidate memory, one junk unresolved-question candidate accumulated
	// 23,015 audit decisions and an OpenRouter call every cadence tick.
	// DecisionCooldownMinutes suppresses re-deciding the same candidate within
	// the window (audit-bloat control); MaxCandidateAttempts parks a candidate
	// after that many executed investigations without resolution;
	// ParkRetryAfterHours is the parking horizon before the candidate may be
	// considered again. Zero disables the corresponding control.
	// DecisionCooldownMinutes is suppress re-deciding same candidate within window.
	// DecisionCooldownMinutes suppresses re-deciding same candidate within window.

	// DecisionCooldownMinutes suppresses re-deciding the same candidate within this window,
	// bounding audit bloat.
	DecisionCooldownMinutes int `json:"decision_cooldown_minutes" toml:"decision_cooldown_minutes" mapstructure:"decision_cooldown_minutes"`
	// MaxCandidateAttempts is park a candidate after N failed investigations.
	MaxCandidateAttempts int `json:"max_candidate_attempts" toml:"max_candidate_attempts" mapstructure:"max_candidate_attempts"`
	// MaxDiagnoseAttempts caps executed attempts for read-only agency candidates (observe, summarize, diagnose)
	// before parking, preventing unchanging working_memory rows from re-running 5 times.
	MaxDiagnoseAttempts int `json:"max_diagnose_attempts" toml:"max_diagnose_attempts" mapstructure:"max_diagnose_attempts"`
	// AttemptWindowHours is attempt-counting window.
	AttemptWindowHours int `json:"attempt_window_hours" toml:"attempt_window_hours" mapstructure:"attempt_window_hours"`
	// ParkRetryAfterHours is parking horizon before reconsidering.
	ParkRetryAfterHours int `json:"park_retry_after_hours" toml:"park_retry_after_hours" mapstructure:"park_retry_after_hours"`
	// QuietHoursEnd is quiet-hours end. (with start)
	QuietHoursEnd string `json:"quiet_hours_end" toml:"quiet_hours_end" mapstructure:"quiet_hours_end"`
	// Outreach sets when the agent may message the operator unasked with its own proposals.
	Outreach AgencyOutreachConfig `json:"outreach" toml:"outreach" mapstructure:"outreach"`
	// EarnedAutonomy sets when the agent may ask to act alone in an action class you often confirm.
	EarnedAutonomy AgencyEarnedAutonomyConfig `json:"earned_autonomy" toml:"earned_autonomy" mapstructure:"earned_autonomy"`
	// NotificationPolicy is notification policy.
	NotificationPolicy string `json:"notification_policy" toml:"notification_policy" mapstructure:"notification_policy"`
	// PreferLocalModel routes agency-delegated (autonomous) turns to a local model
	// (free) instead of a paid cloud provider, with cloud as fallback when no local
	// model is available. Scoped to autonomous turns only — it never affects
	// interactive user turns. Default true: the agency loop runs low-complexity
	// observe/summarize/diagnose checks every cadence tick, so paying a cloud
	// provider for them is the recurring autonomous-cost burn.
	PreferLocalModel bool `json:"prefer_local_model" toml:"prefer_local_model" mapstructure:"prefer_local_model"`
	// ReadOnlyNoReasoning sets NoReasoning on read-only agency turns (observe, summarize, diagnose)
	// when routed to a local hybrid-reasoning model, avoiding 600-900 token thinking overhead per step.
	ReadOnlyNoReasoning bool `json:"read_only_no_reasoning" toml:"read_only_no_reasoning" mapstructure:"read_only_no_reasoning"`
	// ReadOnlyMaxTurns caps ReAct loop iterations for read-only agency turns (observe, summarize, diagnose).
	// 0 defaults to DefaultAgencyReadOnlyMaxTurns; negative disables the read-only-specific cap.
	ReadOnlyMaxTurns int `json:"read_only_max_turns" toml:"read_only_max_turns" mapstructure:"read_only_max_turns"`
}

// EffectiveReadOnlyMaxTurns resolves agency.read_only_max_turns: 0 defaults to
// DefaultAgencyReadOnlyMaxTurns, positive uses the configured cap, negative disables
// the read-only-specific cap (falling back to EffectiveMaxExecutionTurns).
func (c AgencyConfig) EffectiveReadOnlyMaxTurns() int {
	if c.ReadOnlyMaxTurns < 0 {
		return 0
	}
	if c.ReadOnlyMaxTurns == 0 {
		return DefaultAgencyReadOnlyMaxTurns
	}
	return c.ReadOnlyMaxTurns
}

// EffectiveMaxExecutionTurns resolves agency.max_execution_turns: 0 defaults to
// DefaultAgencyMaxExecutionTurns, positive uses the configured cap, negative disables
// the agency-specific cap (inheriting agent.autonomy_max_react_turns).
func (c AgencyConfig) EffectiveMaxExecutionTurns() int {
	if c.MaxExecutionTurns < 0 {
		return 0
	}
	if c.MaxExecutionTurns == 0 {
		return DefaultAgencyMaxExecutionTurns
	}
	return c.MaxExecutionTurns
}

// ValidAgencyLevels / ValidAutonomyLevels / ValidAgencyNotificationPolicies are
// the single source of settable values for the three agency enum fields. They are
// built from the const set above (no re-typed literals) so the validators, the
// config-enum registry, and the UI/API schema (configstate knownEnums) cannot
// drift. Order is the canonical least-to-most order shown in the UI.
func ValidAgencyLevels() []string {
	return []string{AgencyLevelDisabled, AgencyLevelConservative, AgencyLevelBalanced, AgencyLevelProactive, AgencyLevelAggressive}
}

func ValidAutonomyLevels() []string {
	return []string{AutonomyLevelAlwaysAsk, AutonomyLevelAskForWrites, AutonomyLevelAskForSensitive, AutonomyLevelAskOnPolicyEscalation, AutonomyLevelNeverAsk}
}

func ValidAgencyNotificationPolicies() []string {
	return []string{AgencyNotificationSummaryOnly, AgencyNotificationEveryAction, AgencyNotificationSilentAudit}
}

// ValidAgencyLevel / ValidAutonomyLevel / ValidAgencyNotificationPolicy are the
// exported membership predicates over the single-source sets above, consumed by
// the config validator and the configstate config-enum registry.
func ValidAgencyLevel(level string) bool { return containsString(ValidAgencyLevels(), level) }
func ValidAutonomyLevel(level string) bool {
	return containsString(ValidAutonomyLevels(), level)
}
func ValidAgencyNotificationPolicy(p string) bool {
	return containsString(ValidAgencyNotificationPolicies(), p)
}

// AgencyOutreachConfig sets when the agent may message the operator unasked with a proposal
// it generated (dreaming plan phase 3 item 3). The recipients are the operator routes
// (security.operator_sender_ids); agency.quiet_hours_start/end hold every message back.
type AgencyOutreachConfig struct {
	// Enabled lets the agent send its own proposals to the operator unasked. Off by default.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MaxPerDay is the most unasked messages in one local calendar day.
	MaxPerDay int `json:"max_per_day" toml:"max_per_day" mapstructure:"max_per_day"`
	// MinIntervalMinutes is the shortest time between two unasked messages.
	MinIntervalMinutes int `json:"min_interval_minutes" toml:"min_interval_minutes" mapstructure:"min_interval_minutes"`
	// Platforms limits the channels used (for example telegram). Empty = every operator route.
	Platforms []string `json:"platforms" toml:"platforms" mapstructure:"platforms"`
}

// Defaults of agency.outreach.
const (
	DefaultAgencyOutreachMaxPerDay          = 3
	DefaultAgencyOutreachMinIntervalMinutes = 120
)

// QuietHours is a daily local-time window, in minutes after midnight. End before start
// means the window crosses midnight.
type QuietHours struct {
	Start, End int
	Set        bool
}

// ParseQuietHours reads agency.quiet_hours_start and _end ("HH:MM"). Both empty = no quiet hours.
func ParseQuietHours(start, end string) (QuietHours, error) {
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	if start == "" && end == "" {
		return QuietHours{}, nil
	}
	if start == "" || end == "" {
		return QuietHours{}, fmt.Errorf("agency.quiet_hours_start and quiet_hours_end must both be set or both be empty")
	}
	s, err := parseClock(start)
	if err != nil {
		return QuietHours{}, fmt.Errorf("agency.quiet_hours_start: %w", err)
	}
	e, err := parseClock(end)
	if err != nil {
		return QuietHours{}, fmt.Errorf("agency.quiet_hours_end: %w", err)
	}
	return QuietHours{Start: s, End: e, Set: s != e}, nil
}

func parseClock(v string) (int, error) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return 0, fmt.Errorf("want HH:MM, got %q", v)
	}
	return t.Hour()*60 + t.Minute(), nil
}

const minutesPerDay = 24 * 60

// Contains reports whether the local time of now falls inside the quiet window.
func (q QuietHours) Contains(now time.Time) bool {
	return q.containsMinute(now.Hour()*60 + now.Minute())
}

func (q QuietHours) containsMinute(m int) bool {
	if !q.Set {
		return false
	}
	if q.Start < q.End {
		return m >= q.Start && m < q.End
	}
	return m >= q.Start || m < q.End
}

// AgencyEarnedAutonomyConfig sets when the agent may ask to act alone in one action class
// (dreaming plan phase 3 item 6). The agent only asks; the principal's accept writes the grant.
type AgencyEarnedAutonomyConfig struct {
	// Enabled lets the agent ask for a grant. Off by default.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MinDecisions is how many confirm or decline answers in one class the agent needs before it asks.
	MinDecisions int `json:"min_decisions" toml:"min_decisions" mapstructure:"min_decisions"`
	// MinAcceptanceRate is the share of those answers that must be confirmations (0-1).
	MinAcceptanceRate float64 `json:"min_acceptance_rate" toml:"min_acceptance_rate" mapstructure:"min_acceptance_rate"`
	// WindowDays is how far back the answers count, and how long a refused request blocks a new one.
	WindowDays int `json:"window_days" toml:"window_days" mapstructure:"window_days"`
}

// Defaults of agency.earned_autonomy.
const (
	DefaultEarnedAutonomyMinDecisions      = 10
	DefaultEarnedAutonomyMinAcceptanceRate = 0.9
	DefaultEarnedAutonomyWindowDays        = 30
)
