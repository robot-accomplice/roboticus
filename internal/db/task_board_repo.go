package db

import (
	"context"
	"fmt"
	"strings"
)

// task_board_repo.go backs the Agent Task Tracking Board (spec:
// docs/plans/2026-06-09-agent-task-tracking-board.md). It surfaces the durable
// `tasks` table — it does NOT execute or schedule work, only reflects state.
// Two responsibilities: BoardSnapshot (read, grouped lanes x status columns with
// server-side filters) and UpsertWorkOutputTask (the pipeline capture path that
// records a conversational work-output task, deduped per origin session).

// BoardServerWindowDays bounds the live snapshot's terminal-task window so the
// pushed payload cannot grow unbounded as completed tasks accumulate. The client
// applies finer age sub-filters (1d/7d/30d) within this window; terminal tasks
// older than the window are simply not pushed live.
const BoardServerWindowDays = 30

// SourceWorkOutput marks tasks the agent produced as a side effect of a
// conversation turn (an artifact written, a state change, an outbound send).
// Every other source value is a "durable" task (cron/bounty/revenue/agency).
const SourceWorkOutput = "work_output"

// Board lane keys + labels. The lane is derived from a task's source: only
// work_output lands in Agent Work; everything else is Durable. The two are
// never conflated (locked decision, spec §1).
const (
	LaneAgentWork = "agent_work"
	LaneDurable   = "durable"

	laneAgentWorkLabel = "Agent Work"
	laneDurableLabel   = "Durable"
)

// boardColumnOrder is the canonical left-to-right status column order. Statuses
// not listed here are appended after, in first-seen order, so an unexpected
// status is still surfaced rather than dropped.
var boardColumnOrder = []string{"pending", "in_progress", "done", "failed"}

// statusDisplayAliases folds the codebase's historically inconsistent status
// spellings onto the canonical column they belong to (display grouping only;
// each task keeps its raw status). Keeps the board to a clean set of columns.
var statusDisplayAliases = map[string]string{
	"completed": "done",
	"finished":  "done",
	"error":     "failed",
	// The board shows four lifecycle columns: pending → in_progress → done → failed.
	// Cancelled/dismissed fold into failed (non-success terminal) for now; a dedicated
	// "Cancelled" column may be split out later. Each task keeps its raw status.
	"cancelled": "failed",
	"canceled":  "failed",
	"dismissed": "failed",
}

// terminalStatuses are the statuses the completed-age filter may hide. Listed in
// raw (pre-alias) form so the SQL age predicate matches stored values directly.
var terminalStatuses = []string{"done", "completed", "finished", "failed", "error", "cancelled", "canceled", "dismissed"}

// BoardTask is one task as rendered on the board.
type BoardTask struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Description     string `json:"description,omitempty"`
	Status          string `json:"status"`
	Priority        int    `json:"priority"`
	Source          string `json:"source,omitempty"`
	OriginSessionID string `json:"origin_session_id,omitempty"`
	Lane            string `json:"lane"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	// Agent is the agent/subagent that performed the work (work-output tasks); empty for durable tasks.
	Agent string `json:"agent,omitempty"`
	// Summary is the background-LLM card summary as a JSON object
	// {"understood","done","product","location"}. Empty when not yet generated; the UI then falls
	// back to Title/Description.
	Summary string `json:"summary,omitempty"`
}

// BoardColumn is a status column within a lane.
type BoardColumn struct {
	Status string      `json:"status"`
	Tasks  []BoardTask `json:"tasks"`
}

// BoardLane is a swimlane (Agent Work | Durable) with its status columns.
type BoardLane struct {
	Key     string        `json:"key"`
	Label   string        `json:"label"`
	Columns []BoardColumn `json:"columns"`
}

// BoardFilters are applied server-side and echoed back so the UI reflects the
// active filter state.
type BoardFilters struct {
	// Sources multi-selects durable sources to show; empty = all sources.
	Sources []string `json:"source"`
	// CompletedMaxAgeDays hides terminal tasks whose updated_at is older than N
	// days; 0 means "all" (no age hiding). Non-terminal tasks are always shown.
	CompletedMaxAgeDays int `json:"completed_max_age_days"`
}

// BoardSnapshot is the full board payload pushed over the tasks.board topic.
type BoardSnapshot struct {
	Lanes   []BoardLane  `json:"lanes"`
	Sources []string     `json:"sources"`
	Filters BoardFilters `json:"filters"`
}

// TaskBoardRepository reads/writes the durable tasks table for the board.
type TaskBoardRepository struct {
	q Querier
}

// NewTaskBoardRepository constructs a board repository over the given querier.
func NewTaskBoardRepository(q Querier) *TaskBoardRepository {
	return &TaskBoardRepository{q: q}
}

// laneForSource maps a task source onto its swimlane.
func laneForSource(source string) (key, label string) {
	if source == SourceWorkOutput {
		return LaneAgentWork, laneAgentWorkLabel
	}
	return LaneDurable, laneDurableLabel
}

// displayStatus folds a raw status onto its canonical board column.
func displayStatus(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if alias, ok := statusDisplayAliases[s]; ok {
		return alias
	}
	return s
}

// BoardSnapshot returns the board grouped into lanes x status columns, applying
// the source and completed-age filters server-side. The distinct source list is
// computed unfiltered so the UI can always offer every source to filter by.
func (r *TaskBoardRepository) BoardSnapshot(ctx context.Context, filters BoardFilters) (BoardSnapshot, error) {
	sources, err := r.distinctSources(ctx)
	if err != nil {
		return BoardSnapshot{}, err
	}

	args := make([]any, 0, len(filters.Sources)+1)
	where := make([]string, 0, 2)

	if len(filters.Sources) > 0 {
		// The source filter isolates DURABLE sub-sources (spec §4); the Agent Work
		// lane (work_output) is the headline and stays visible regardless.
		placeholders := make([]string, len(filters.Sources))
		args = append(args, SourceWorkOutput)
		for i, s := range filters.Sources {
			placeholders[i] = "?"
			args = append(args, s)
		}
		where = append(where, "(source = ? OR COALESCE(source,'') IN ("+strings.Join(placeholders, ",")+"))")
	}

	if filters.CompletedMaxAgeDays > 0 {
		// Terminal tasks shown only when recently updated; non-terminal always.
		termPlaceholders := make([]string, len(terminalStatuses))
		for i, s := range terminalStatuses {
			termPlaceholders[i] = "?"
			args = append(args, s)
		}
		args = append(args, fmt.Sprintf("-%d days", filters.CompletedMaxAgeDays))
		where = append(where, "(lower(status) NOT IN ("+strings.Join(termPlaceholders, ",")+
			") OR updated_at > datetime('now', ?))")
	}

	query := `SELECT id, COALESCE(title,''), COALESCE(description,''), status, priority,
	                 COALESCE(source,''), COALESCE(origin_session_id,''), created_at, updated_at,
	                 COALESCE(agent,''), COALESCE(summary,'')
	            FROM tasks`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY priority DESC, updated_at DESC, created_at DESC"

	rows, err := r.q.QueryContext(ctx, query, args...)
	if err != nil {
		return BoardSnapshot{}, err
	}
	defer func() { _ = rows.Close() }()

	tasks := make([]BoardTask, 0)
	for rows.Next() {
		var t BoardTask
		if err := rows.Scan(&t.ID, &t.Title, &t.Description, &t.Status, &t.Priority,
			&t.Source, &t.OriginSessionID, &t.CreatedAt, &t.UpdatedAt, &t.Agent, &t.Summary); err != nil {
			return BoardSnapshot{}, err
		}
		t.Lane, _ = laneForSource(t.Source)
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return BoardSnapshot{}, err
	}

	return BoardSnapshot{
		Lanes:   groupIntoLanes(tasks),
		Sources: sources,
		Filters: filters,
	}, nil
}

// groupIntoLanes buckets tasks into the two fixed lanes x ordered status columns.
// Both lanes are always present (empty columns omitted within a lane); columns
// follow boardColumnOrder, with any unexpected status appended after.
func groupIntoLanes(tasks []BoardTask) []BoardLane {
	lanes := []BoardLane{
		{Key: LaneAgentWork, Label: laneAgentWorkLabel},
		{Key: LaneDurable, Label: laneDurableLabel},
	}
	// laneIndex -> ordered column statuses seen -> tasks
	cols := map[string]map[string][]BoardTask{
		LaneAgentWork: {},
		LaneDurable:   {},
	}
	order := map[string][]string{LaneAgentWork: {}, LaneDurable: {}}

	for _, t := range tasks {
		col := displayStatus(t.Status)
		if _, seen := cols[t.Lane][col]; !seen {
			order[t.Lane] = append(order[t.Lane], col)
		}
		cols[t.Lane][col] = append(cols[t.Lane][col], t)
	}

	for i := range lanes {
		lane := lanes[i].Key
		for _, status := range orderedColumns(order[lane]) {
			lanes[i].Columns = append(lanes[i].Columns, BoardColumn{
				Status: status,
				Tasks:  cols[lane][status],
			})
		}
	}
	return lanes
}

// orderedColumns sorts the seen statuses by boardColumnOrder, appending any
// not in the canonical order afterward in first-seen order.
func orderedColumns(seen []string) []string {
	rank := make(map[string]int, len(boardColumnOrder))
	for i, s := range boardColumnOrder {
		rank[s] = i
	}
	known := make([]string, 0, len(seen))
	extra := make([]string, 0)
	for _, s := range seen {
		if _, ok := rank[s]; ok {
			known = append(known, s)
		} else {
			extra = append(extra, s)
		}
	}
	// stable insertion sort of known by rank (small N, columns are few)
	for i := 1; i < len(known); i++ {
		for j := i; j > 0 && rank[known[j]] < rank[known[j-1]]; j-- {
			known[j], known[j-1] = known[j-1], known[j]
		}
	}
	return append(known, extra...)
}

// distinctSources returns the non-empty source values present, for the filter UI.
func (r *TaskBoardRepository) distinctSources(ctx context.Context) ([]string, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT DISTINCT source FROM tasks WHERE source IS NOT NULL AND source <> '' AND source <> ? ORDER BY source`,
		SourceWorkOutput)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RecordWorkOutputTask inserts a TERMINAL conversational work-output task — Done
// or Failed, because the agent has ceased this turn's work. Each capture is its
// own row: a work-output task records a concluded delivery attempt, so there is
// no open-task continuation to dedup against. Returns the new task id.
func (r *TaskBoardRepository) RecordWorkOutputTask(ctx context.Context, originSessionID, title, description, status, agent, summary string, durationSeconds int) (string, error) {
	if strings.TrimSpace(originSessionID) == "" {
		return "", fmt.Errorf("task board: origin_session_id required for work-output capture")
	}
	if strings.TrimSpace(status) == "" {
		status = "done"
	}
	if durationSeconds < 0 {
		durationSeconds = 0
	}
	id := NewID()
	// created_at is back-dated by the turn duration so the task carries a real
	// span (start..end) for the Gantt view; updated_at is the completion time.
	if _, err := r.q.ExecContext(ctx,
		`INSERT INTO tasks (id, title, description, status, priority, source, origin_session_id, agent, summary, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, datetime('now', ?), datetime('now'))`,
		id, title, description, status, SourceWorkOutput, originSessionID, agent, summary,
		fmt.Sprintf("-%d seconds", durationSeconds)); err != nil {
		return "", err
	}
	return id, nil
}
