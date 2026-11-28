package db

import (
	"context"
	"database/sql"
	"fmt"
)

// SubagentRetirementDays is how long a subagent may go without real use before it is a
// retirement candidate. One constant feeds both the preview and the action.
const SubagentRetirementDays = 30

// SubagentRetirementReason is recorded on every retirement audit row.
var SubagentRetirementReason = fmt.Sprintf("no session or delegation activity in %d days", SubagentRetirementDays)

// SubagentRetirementCandidate is one enabled subagent whose last real use is past the threshold.
type SubagentRetirementCandidate struct {
	ID          string
	Name        string
	DisplayName *string
	Model       string
	Role        string
	CreatedAt   string
	LastUsedAt  string
}

// subagentRetirementCandidatesSQL is the single definition of "unused".
//
// Last use is the latest of: a session reply by the subagent, a delegation to it (any status: an
// assignment is use), or its creation (so a new subagent gets a full grace window). Both activity
// tables key the subagent by name or by id, so both are matched. sub_agents.last_used_at is NOT
// read: the daemon stamps it for every subagent at startup, so it means "loaded", not "used".
// datetime() normalizes the mixed timestamp formats; a row whose created_at does not parse has a
// NULL last use and is never a candidate (fail safe: keep). sessions.updated_at is epoch ms
// (KOP-434), so it is converted before datetime(); without the conversion datetime() returns NULL
// and every subagent reads as last used when it was created, retiring the ones still in use.
const subagentRetirementCandidatesSQL = `
WITH usage AS (
  SELECT sa.id, sa.name, sa.display_name, sa.model, sa.role, sa.created_at,
         MAX(datetime(sa.created_at),
             COALESCE((SELECT MAX(datetime(s.updated_at / 1000, 'unixepoch')) FROM sessions s
                        WHERE s.agent_id IN (sa.name, sa.id)), datetime(sa.created_at)),
             COALESCE((SELECT MAX(datetime(d.created_at)) FROM agent_delegation_outcomes d
                        WHERE d.subagent_id IN (sa.name, sa.id)), datetime(sa.created_at))
         ) AS last_used_at
    FROM sub_agents sa
   WHERE sa.enabled = 1
     AND lower(trim(sa.role)) IN ('subagent', 'specialist')
)
SELECT id, name, display_name, model, role, created_at, last_used_at
  FROM usage
 WHERE last_used_at < datetime('now', ?)
 ORDER BY last_used_at ASC, name ASC`

// ListSubagentRetirementCandidates previews what RetireUnusedSubagents would retire now.
func ListSubagentRetirementCandidates(ctx context.Context, q Querier) ([]SubagentRetirementCandidate, error) {
	rows, err := q.QueryContext(ctx, subagentRetirementCandidatesSQL, fmt.Sprintf("-%d days", SubagentRetirementDays))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]SubagentRetirementCandidate, 0)
	for rows.Next() {
		var c SubagentRetirementCandidate
		if err := rows.Scan(&c.ID, &c.Name, &c.DisplayName, &c.Model, &c.Role, &c.CreatedAt, &c.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RetireUnusedSubagents disables every current candidate and writes one subagent_retirements row
// per agent, all in ONE transaction: the selection, the disables and the audit rows commit or roll
// back together, so no subagent goes dark without a record of why. It returns the retired agents.
func RetireUnusedSubagents(ctx context.Context, store *Store, actor string) ([]SubagentRetirementCandidate, error) {
	var retired []SubagentRetirementCandidate
	err := store.InTx(ctx, func(tx *sql.Tx) error {
		candidates, err := ListSubagentRetirementCandidates(ctx, tx)
		if err != nil {
			return err
		}
		for _, c := range candidates {
			if _, err := tx.ExecContext(ctx,
				`UPDATE sub_agents SET enabled = 0 WHERE id = ? AND enabled = 1`, c.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO subagent_retirements (id, subagent_id, name, last_used_at, reason, actor)
				 VALUES (?, ?, ?, ?, ?, ?)`,
				NewID(), c.ID, c.Name, c.LastUsedAt, SubagentRetirementReason, actor); err != nil {
				return err
			}
		}
		retired = candidates
		return nil
	})
	if err != nil {
		return nil, err
	}
	return retired, nil
}
