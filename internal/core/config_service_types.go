// Code organization: part of package core, split from config_service.go (~500-line cap).
package core

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// DBExecer is the narrow interface for database writes needed by config service.
// Avoids importing internal/db which would create a cycle (core → db → core).
type DBExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// ConfigPatchOptions controls config mutation behavior that depends on
// operator confirmation rather than schema validity.
type ConfigPatchOptions struct {
	ConfirmUnsafe          bool
	AllowAuthorityMutation bool
	// AllowAuthoritySurface allows a change of security, approvals, wallet or server.api_key, and
	// no agency change: the dashboard settings confirm it with one click, while an agency change
	// keeps its typed confirmation (authoritySurface).
	AllowAuthoritySurface bool

	// BackupExisting snapshots the current config before it is replaced.
	//
	// For callers that REPLACE the config wholesale (the setup wizard, a migration import) rather
	// than patch it: a patch merges into what is already there, but a wholesale write discards it,
	// so the operator's hand-tuned config is gone with nothing to restore from. Patch callers leave
	// this false -- a .bak per `config set` would be pure churn.
	BackupExisting bool

	// MergeMapSections deep-merges map-typed sections (such as providers) instead of replacing
	// the whole map. Dotted single-field callers (such as set_config) set this so updating
	// providers.<name>.<field> preserves sibling providers and sibling fields on <name>.
	MergeMapSections bool
}

// UnsafeConfigChangeError reports a valid but unsafe config mutation that
// requires explicit operator confirmation before persistence.
type UnsafeConfigChangeError struct {
	Warnings []string
}

func (e *UnsafeConfigChangeError) Error() string {
	if e == nil || len(e.Warnings) == 0 {
		return "unsafe configuration change requires confirmation"
	}
	return strings.Join(e.Warnings, "; ")
}

// IsUnsafeConfigChangeError unwraps unsafe config confirmation errors.
func IsUnsafeConfigChangeError(err error) (*UnsafeConfigChangeError, bool) {
	var unsafeErr *UnsafeConfigChangeError
	if errors.As(err, &unsafeErr) {
		return unsafeErr, true
	}
	return nil, false
}

// AuthorityConfigChangeError reports a config mutation that changes the
// runtime authority envelope and is not allowed on the current mutation surface.
type AuthorityConfigChangeError struct {
	Warnings []string
	// Confirmable is true when the change touches only the authority surface, so a caller with
	// AllowAuthoritySurface may confirm it.
	Confirmable bool
}

func (e *AuthorityConfigChangeError) Error() string {
	if e == nil || len(e.Warnings) == 0 {
		return "authority-bearing configuration change is not allowed on this surface"
	}
	return strings.Join(e.Warnings, "; ")
}

// IsAuthorityConfigChangeError unwraps authority-surface config errors.
func IsAuthorityConfigChangeError(err error) (*AuthorityConfigChangeError, bool) {
	var authorityErr *AuthorityConfigChangeError
	if errors.As(err, &authorityErr) {
		return authorityErr, true
	}
	return nil, false
}

// InvalidConfigSectionError reports a request for a config section that is not
// part of the supported mutable config surface.
type InvalidConfigSectionError struct {
	Section string
}

func (e *InvalidConfigSectionError) Error() string {
	if strings.TrimSpace(e.Section) == "" {
		return "section is required"
	}
	return "unknown config section"
}

// IsInvalidConfigSectionError unwraps invalid section errors.
func IsInvalidConfigSectionError(err error) (*InvalidConfigSectionError, bool) {
	var sectionErr *InvalidConfigSectionError
	if errors.As(err, &sectionErr) {
		return sectionErr, true
	}
	return nil, false
}

// ConfigValidationError reports a client-supplied config mutation that failed
// schema or semantic validation.
type ConfigValidationError struct {
	Message string
	Err     error
}

func (e *ConfigValidationError) Error() string {
	if e == nil {
		return "config validation failed"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "config validation failed"
}

func (e *ConfigValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsConfigValidationError unwraps config validation errors so connectors do not
// classify domain failures by string prefix.
func IsConfigValidationError(err error) (*ConfigValidationError, bool) {
	var validationErr *ConfigValidationError
	if errors.As(err, &validationErr) {
		return validationErr, true
	}
	return nil, false
}
