package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/mechanic"
)

// MechanicRepairTool lets the agent run the mechanic database-repair routine at
// the user's direction — only when the user explicitly asks it to repair or fix
// its database/state. It calls the same shared mechanic.RunDatabaseRepair core
// the `kopos mechanic --repair` CLI uses, so neither surface duplicates the
// repair logic.
//
// It runs inside the daemon against the live store's own connection, so it uses
// the online-safe incremental vacuum (never a full VACUUM, which would take an
// exclusive lock on the running database).
type MechanicRepairTool struct {
	store                   *db.Store
	quarantineRetentionDays int
	sessionRetentionDays    int
	memoryRetention         *core.MemoryRetentionConfig
}

// NewMechanicRepairTool creates a mechanic self-repair tool bound to the live
// store and the configured quarantine- and session-retention windows. Both are
// passed rather than defaulted so an agent-initiated repair reclaims on exactly
// the operator's windows, not a second set the operator never configured.
func NewMechanicRepairTool(store *db.Store, quarantineRetentionDays, sessionRetentionDays int, memoryRetention *core.MemoryRetentionConfig) *MechanicRepairTool {
	return &MechanicRepairTool{
		store:                   store,
		quarantineRetentionDays: quarantineRetentionDays,
		sessionRetentionDays:    sessionRetentionDays,
		memoryRetention:         memoryRetention,
	}
}

func (t *MechanicRepairTool) Name() string { return "mechanic_repair" }
func (t *MechanicRepairTool) Description() string {
	return "Run the mechanic database-repair routine ONLY when the user explicitly asks you to " +
		"repair or fix your database/state: snapshot-safe integrity check, FTS index rebuild, " +
		"stale-data prune, online-safe vacuum, and operator memory/state hygiene. Reports what was " +
		"repaired plus the post-repair integrity result and any dead-letter backlog. Do not call this " +
		"on your own initiative."
}
func (t *MechanicRepairTool) Risk() RiskLevel { return RiskDangerous }
func (t *MechanicRepairTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"prune": {
				"type": "boolean",
				"description": "Also clear expired cron leases and old abuse events (default: true)",
				"default": true
			}
		}
	}`)
}

func (t *MechanicRepairTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t.store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	// Default prune to true; honor an explicit false if the user scopes it down.
	args := struct {
		Prune *bool `json:"prune"`
	}{}
	if params != "" {
		_ = json.Unmarshal([]byte(params), &args)
	}
	prune := true
	if args.Prune != nil {
		prune = *args.Prune
	}

	report, err := mechanic.RunDatabaseRepair(ctx, t.store, mechanic.RepairOptions{
		Prune:                   prune,
		FullVacuum:              false, // daemon-resident: online-safe incremental vacuum only
		QuarantineRetentionDays: t.quarantineRetentionDays,
		SessionRetentionDays:    t.sessionRetentionDays,
		MemoryRetention:         t.memoryRetention,
	})
	if err != nil {
		return nil, fmt.Errorf("mechanic repair failed: %w", err)
	}

	data, err := json.Marshal(report)
	if err != nil {
		return nil, fmt.Errorf("marshal repair report: %w", err)
	}
	return &Result{Output: string(data), Source: "builtin"}, nil
}
