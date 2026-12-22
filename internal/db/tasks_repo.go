package db

import (
	"context"
	"database/sql"
)

type TaskRow struct {
	ID          string
	Phase       string
	ParentID    string
	Goal        string
	CurrentStep int
	CreatedAt   string
	UpdatedAt   string
}

type TasksRepository struct {
	q Querier
}

func NewTasksRepository(q Querier) *TasksRepository {
	return &TasksRepository{q: q}
}

func (r *TasksRepository) List(ctx context.Context, phase string) ([]TaskRow, error) {
	query := `SELECT id, phase, parent_id, goal, current_step, created_at, updated_at FROM agent_tasks`
	var args []any
	if phase != "" {
		query += " WHERE phase = ?"
		args = append(args, phase)
	}
	query += " ORDER BY created_at DESC"

	rows, err := r.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result []TaskRow
	for rows.Next() {
		var tr TaskRow
		var parentID sql.NullString
		if err := rows.Scan(&tr.ID, &tr.Phase, &parentID, &tr.Goal, &tr.CurrentStep, &tr.CreatedAt, &tr.UpdatedAt); err != nil {
			return nil, err
		}
		tr.ParentID = parentID.String
		result = append(result, tr)
	}
	return result, rows.Err()
}

func (r *TasksRepository) ListSubtasks(ctx context.Context, parentID string) ([]TaskRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, phase, parent_id, goal, current_step, created_at, updated_at FROM agent_tasks WHERE parent_id = ? ORDER BY created_at ASC`,
		parentID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result []TaskRow
	for rows.Next() {
		var tr TaskRow
		var pid sql.NullString
		if err := rows.Scan(&tr.ID, &tr.Phase, &pid, &tr.Goal, &tr.CurrentStep, &tr.CreatedAt, &tr.UpdatedAt); err != nil {
			return nil, err
		}
		tr.ParentID = pid.String
		result = append(result, tr)
	}
	return result, rows.Err()
}
