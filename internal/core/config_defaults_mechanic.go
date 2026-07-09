// config_defaults_mechanic.go — default constants for the mechanic subsystem,
// split from config_defaults.go by responsibility (~500-line cap). These are the
// code defaults MechanicConfig's Effective* resolvers fall back to when a knob is
// unset (0), keeping every threshold config-driven rather than a hardcoded
// literal in the domain.

package core

// DefaultMechanicQuarantineRetentionDays bounds how long the mechanic keeps a
// quarantined row/file before the retention purge reclaims it.
const DefaultMechanicQuarantineRetentionDays = 30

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
