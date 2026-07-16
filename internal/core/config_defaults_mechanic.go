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
