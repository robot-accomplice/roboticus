// config_defaults_mechanic.go — default constants for the mechanic subsystem,
// split from config_defaults.go by responsibility (~500-line cap). These are the
// code defaults MechanicConfig's Effective* resolvers fall back to when a knob is
// unset (0), keeping every threshold config-driven rather than a hardcoded
// literal in the domain.

package core

// DefaultMechanicQuarantineRetentionDays bounds how long the mechanic keeps a
// quarantined row/file before the retention purge reclaims it.
const DefaultMechanicQuarantineRetentionDays = 30

// DefaultSessionRetentionDays is how long a DORMANT conversation is kept before the
// reaper deletes it and its turns/messages/telemetry. Deliberately 3x the quarantine
// window: that window reclaims framework junk, while this one deletes the USER's
// conversation history, which earns a far more generous default.
const DefaultSessionRetentionDays = 90

// Retention defaults for the compliance-governed record classes (retention.*). Each is
// deliberately generous: these are the money, authority, and security trails, and the cost of
// keeping a low-volume row too long is far smaller than the cost of not being able to answer a
// question about it later. They are DEFAULTS, not limits -- the user may set any value, and the
// advisory floors below only trigger education, never refusal.

// DefaultFinancialRetentionDays keeps transactions/x402_payments/inference_costs for ~7 years,
// the common statutory floor for accounting and tax records.
const DefaultFinancialRetentionDays = 2555 // ~7 years

// DefaultAuditRetentionDays keeps the authority/accountability trail (the Rule 14 record of what
// the agent did autonomously) for ~2 years.
const DefaultAuditRetentionDays = 730 // ~2 years

// DefaultSecurityRetentionDays keeps abuse/security forensics for ~1 year, long enough to
// investigate a slow-burn incident.
const DefaultSecurityRetentionDays = 365 // ~1 year

// DefaultScratchpadArchiveRetentionDays keeps an expired task scratchpad as a forensic document
// for ~90 days. A pad from a failed multi-stage run is the recorded state needed to root-cause
// that failure, so the window has to outlast the point at which anyone notices the failure -- but
// a scratchpad is ephemeral task state by definition, not a compliance record, so it does not
// earn the year-plus windows the audit and security trails get.
const DefaultScratchpadArchiveRetentionDays = 90

// Advisory floors. These do NOT clamp: a shorter value is honored and logged with the
// consequence. The framework's job is to make sure the user knows what they are giving up, not to
// overrule a compliance decision that is theirs to make.
const (
	FinancialRetentionAdvisoryFloorDays = 365
	AuditRetentionAdvisoryFloorDays     = 180
	SecurityRetentionAdvisoryFloorDays  = 90
)

// SessionRetentionMinDays floors sessions.retention_days. A misconfigured small or
// zero value must degrade to a safe window rather than wipe conversation history --
// the same fail-safe posture the diagnostics retention floor takes, but guarding user
// data rather than telemetry. An operator wanting a shorter lifetime deletes
// conversations explicitly; hygiene never becomes that instrument by misconfiguration.
const SessionRetentionMinDays = 30

// Disk-reclaim retention defaults for the mechanic DISK domain. Verified DB
// snapshots are large (~378MB each) so the recovery window is deliberately
// shallow; unclassified hand-named backups keep a wider window because they are
// the operator's own checkpoints.
const (
	DefaultDiskDBSnapshotRetentionCount      = 3
	DefaultDiskCorruptForensicRetentionCount = 1
	DefaultDiskRecoveryRetentionCount        = 3
	DefaultDiskAdHocBackupRetentionCount     = 7
)

// DefaultCaptureStrayMaxAgeHours is how old a media-capture scratch directory
// must be before the disk domain treats it as stranded.
//
// It is an AGE floor rather than a keep-count because these are not a retained
// population: every one is meant to be deleted by its creator when the capture
// finishes, so a surviving directory is already evidence of a crashed capture.
// The floor exists only so a LONG-RUNNING capture is never mistaken for a stray
// -- 24h is far beyond any single capture and still reclaims a stray the same day.
const DefaultCaptureStrayMaxAgeHours = 24

// DefaultOrphanProfileMinIdleHours is how long a managed browser profile must have gone untouched
// before the disk domain will propose reclaiming it as orphaned.
//
// Identity already excludes the LIVE profile, so this floor guards the case identity cannot see: a
// browser still writing to a profile the config no longer points at (a profile_dir changed while
// the daemon runs). Deleting that profile destroys logged-in sessions, so the floor is generous.
const DefaultOrphanProfileMinIdleHours = 24
