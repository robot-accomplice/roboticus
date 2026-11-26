package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"kopos/internal/cronstate"
	"kopos/internal/db"
	scheduler "kopos/internal/schedule"
)

// cronToolOneShotAliases are schedule values that mean "run once" rather than a
// recurring cron expression. A one-shot resolves to a ScheduleAt job that the
// worker disables after a single run — so a one-time task can never be left as a
// recurring "* * * * *" job that fires forever (the runaway-cron incident).
var cronToolOneShotAliases = map[string]struct{}{
	"now": {}, "once": {}, "immediately": {}, "immediate": {},
	"one-time": {}, "one time": {}, "asap": {},
}

// resolveCronToolSchedule maps a schedule string to a (kind, expr) pair: a
// one-shot alias or an ISO-8601 timestamp becomes a ScheduleAt ("at") one-shot;
// anything else is validated as a recurring cron expression.
func resolveCronToolSchedule(schedule string, now time.Time) (kind, expr string, err error) {
	trimmed := strings.TrimSpace(schedule)
	if trimmed == "" {
		return "", "", fmt.Errorf("schedule is required for create")
	}
	if _, ok := cronToolOneShotAliases[strings.ToLower(trimmed)]; ok {
		return "at", now.UTC().Format(time.RFC3339), nil
	}
	if t, perr := time.Parse(time.RFC3339, trimmed); perr == nil {
		return "at", t.UTC().Format(time.RFC3339), nil
	}
	validated, verr := validateCronToolSchedule(trimmed)
	if verr != nil {
		return "", "", verr
	}
	return "cron", validated, nil
}

const (
	cronActionCreate    = "create"
	cronActionDelete    = "delete"
	cronActionHistory   = "history"
	cronActionList      = "list"
	cronActionRun       = "run"
	cronFieldCount      = 5
	cronMinuteField     = 0
	cronHourField       = 1
	cronDayOfMonthField = 2
	cronMonthField      = 3
	cronDayOfWeekField  = 4
	cronWildcardField   = "*"
	cronStepPrefix      = "*/"
)

// CronTool lets the agent manage scheduled cron jobs.
type CronTool struct{}

func (t *CronTool) Name() string { return "cron" }
func (t *CronTool) Description() string {
	return "Manage scheduled cron jobs (create, list, history, run, delete). List returns schedule and task payload evidence. History returns recent run evidence. Run queues an enabled job for immediate scheduler pickup; verify completion with history. Create requires a schedule and task/payload: for a RECURRING task use a cron expression (e.g. */5 * * * *); for a ONE-TIME task use 'now' or an ISO-8601 timestamp: a one-time task runs exactly once and is NOT left as a recurring job. Never use a recurring cron expression for a task meant to run once; ask for missing create inputs before calling."
}
func (t *CronTool) Risk() RiskLevel { return RiskCaution }
func (t *CronTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action":   {"type": "string", "enum": ["create", "list", "history", "run", "delete"], "description": "Action to perform"},
			"name":     {"type": "string", "description": "Job name (for create; derived from task if omitted)"},
			"schedule": {"type": "string", "description": "Required for create. A cron expression for a RECURRING task (e.g. */5 * * * *), OR 'now' / an ISO-8601 timestamp for a ONE-TIME task that runs exactly once (never a recurring expression for a one-time task)."},
			"task":     {"type": "string", "description": "Required for create. Concrete task description / payload the cron job should run."},
			"id":       {"type": "string", "description": "Job ID or name (for run/delete)"},
			"limit":    {"type": "integer", "description": "Maximum rows for history; defaults to 20."}
		},
		"required": ["action"],
		"allOf": [
			{
				"if": {"properties": {"action": {"const": "create"}}},
				"then": {"required": ["schedule", "task"]}
			},
			{
				"if": {"properties": {"action": {"const": "delete"}}},
				"then": {"required": ["id"]}
			},
			{
				"if": {"properties": {"action": {"const": "run"}}},
				"then": {"required": ["id"]}
			}
		]
	}`)
}

func (t *CronTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Action     string `json:"action"`
		Subcommand string `json:"subcommand"`
		Name       string `json:"name"`
		Schedule   string `json:"schedule"`
		Task       string `json:"task"`
		ID         string `json:"id"`
		Limit      int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	action := normalizeCronAction(args.Action, args.Subcommand)
	switch action {
	case cronActionList:
		return t.list(ctx, tctx)
	case cronActionHistory:
		return t.history(ctx, args.Limit, tctx)
	case cronActionRun:
		return t.run(ctx, args.ID, tctx)
	case cronActionCreate:
		return t.create(ctx, args.Name, args.Schedule, args.Task, tctx)
	case cronActionDelete:
		return t.delete(ctx, args.ID, tctx)
	default:
		return nil, fmt.Errorf("unknown action %q; use create, list, history, run, or delete", action)
	}
}

func normalizeCronAction(action, subcommand string) string {
	action = strings.ToLower(strings.TrimSpace(action))
	if action != "" {
		return action
	}
	return strings.ToLower(strings.TrimSpace(subcommand))
}

func (t *CronTool) list(ctx context.Context, tctx *Context) (*Result, error) {
	rows, err := tctx.Store.QueryContext(ctx,
		`SELECT id, name, schedule_expr, enabled, COALESCE(payload_json, ''),
		        last_run_at, COALESCE(last_status, ''), next_run_at
		   FROM cron_jobs ORDER BY id DESC LIMIT 20`)
	if err != nil {
		return nil, fmt.Errorf("query cron_jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type job struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Schedule string `json:"schedule"`
		Enabled  bool   `json:"enabled"`
		Task     string `json:"task,omitempty"`
		Payload  string `json:"payload,omitempty"`
		// Execution status — always present (explicit "never"/"never_run" when a
		// job has not executed) so the agent reports real run history instead of
		// inferring "scheduled, therefore working" from configuration.
		LastRun    string `json:"last_run"`
		LastStatus string `json:"last_status"`
		NextRun    string `json:"next_run"`
	}

	var jobs []job
	for rows.Next() {
		var j job
		var schedExpr *string
		var enabled int
		var payload string
		var lastRun, nextRun *int64
		if err := rows.Scan(&j.ID, &j.Name, &schedExpr, &enabled, &payload, &lastRun, &j.LastStatus, &nextRun); err != nil {
			return nil, fmt.Errorf("scan cron_jobs row: %w", err)
		}
		j.LastRun, j.NextRun = db.EpochMsText(lastRun), db.EpochMsText(nextRun)
		if schedExpr != nil {
			j.Schedule = *schedExpr
		}
		j.Enabled = enabled != 0
		if j.LastRun == "" {
			j.LastRun = "never"
		}
		if j.LastStatus == "" {
			j.LastStatus = "never_run"
		}
		if j.NextRun == "" {
			j.NextRun = "unscheduled"
		}
		j.Payload = strings.TrimSpace(payload)
		if j.Payload != "" {
			var decoded map[string]string
			if err := json.Unmarshal([]byte(j.Payload), &decoded); err == nil {
				j.Task = strings.TrimSpace(decoded["task"])
			}
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cron_jobs: %w", err)
	}

	if len(jobs) == 0 {
		return &Result{Output: "No cron jobs found."}, nil
	}

	data, err := json.Marshal(jobs)
	if err != nil {
		return nil, fmt.Errorf("marshal jobs: %w", err)
	}
	return &Result{Output: string(data)}, nil
}

func (t *CronTool) history(ctx context.Context, limit int, tctx *Context) (*Result, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	data, err := cronstate.ReadRuns(ctx, tctx.Store, limit)
	if err != nil {
		return nil, fmt.Errorf("query cron run history: %w", err)
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("marshal cron run history: %w", err)
	}
	return &Result{Output: string(encoded)}, nil
}

func (t *CronTool) run(ctx context.Context, idOrName string, tctx *Context) (*Result, error) {
	data, err := cronstate.QueueJobNow(ctx, tctx.Store, idOrName)
	if err != nil {
		return nil, fmt.Errorf("queue cron job for immediate run: %w", err)
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("marshal cron run queue result: %w", err)
	}
	return &Result{Output: string(encoded)}, nil
}

func (t *CronTool) create(ctx context.Context, name, schedule, task string, tctx *Context) (*Result, error) {
	name = strings.TrimSpace(name)
	task = strings.TrimSpace(task)
	scheduleKind, schedule, err := resolveCronToolSchedule(schedule, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = deriveCronJobName(task)
	}
	if task == "" {
		return nil, fmt.Errorf("task is required for create")
	}

	payload, err := json.Marshal(map[string]string{"task": task})
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	// Default delivery to the current session's channel so cron output reaches the user.
	deliveryMode := "none"
	deliveryChannel := ""
	deliveryRecipient := ""
	if tctx.Channel != "" && strings.TrimSpace(tctx.RecipientID) != "" {
		deliveryMode = "push"
		deliveryChannel = tctx.Channel
		deliveryRecipient = strings.TrimSpace(tctx.RecipientID)
	}

	// Route through the shared cron write seam (the same path REST/WS use) so the
	// no-op-action, agent_id, and delivery invariants are enforced identically.
	// Delivery is defaulted to the live session channel above when present; when
	// there is no channel (an autonomous turn), an output-generating job is
	// rejected here. The tool returns that error, which the agent loop surfaces as
	// an honest tool failure ("I couldn't schedule that without a delivery
	// channel") rather than silently persisting an undeliverable job.
	id, err := cronstate.CreateJobRecord(ctx, tctx.Store, cronstate.JobCreate{
		Name:              name,
		ScheduleKind:      scheduleKind,
		ScheduleExpr:      schedule,
		AgentID:           tctx.AgentID,
		PayloadJSON:       string(payload),
		DeliveryMode:      deliveryMode,
		DeliveryChannel:   deliveryChannel,
		DeliveryRecipient: deliveryRecipient,
		// The job's runs are capped at the authority of the turn that wrote it.
		CreatorAuthority: tctx.Authority,
	})
	if err != nil {
		return nil, fmt.Errorf("create cron job: %w", err)
	}

	return &Result{Output: fmt.Sprintf("Created cron job %q (id=%s, schedule=%s, task=%q, delivery=%s/%s, recipient=%s)", name, id, schedule, task, deliveryMode, deliveryChannel, deliveryRecipient)}, nil
}

func validateCronToolSchedule(schedule string) (string, error) {
	schedule = strings.TrimSpace(schedule)
	if schedule == "" {
		return "", fmt.Errorf("schedule is required for create")
	}
	if !scheduler.IsValidCronExpression(schedule) {
		return "", fmt.Errorf("invalid cron expression %q; use a standard five-field cron expression such as */5 * * * * for every five minutes", schedule)
	}
	fields := strings.Fields(schedule)
	if len(fields) != cronFieldCount {
		return schedule, nil
	}
	if normalized, ok := normalizeMisplacedMinuteCadence(fields); ok {
		return normalized, nil
	}
	return schedule, nil
}

func normalizeMisplacedMinuteCadence(fields []string) (string, bool) {
	if len(fields) != cronFieldCount {
		return "", false
	}
	if fields[cronMinuteField] != cronWildcardField {
		return "", false
	}
	step := ""
	for idx := cronHourField; idx <= cronDayOfWeekField; idx++ {
		field := fields[idx]
		if field == cronWildcardField {
			continue
		}
		if !strings.HasPrefix(field, cronStepPrefix) || step != "" {
			return "", false
		}
		step = field
	}
	if step == "" {
		return "", false
	}
	return strings.Join([]string{step, cronWildcardField, cronWildcardField, cronWildcardField, cronWildcardField}, " "), true
}

func deriveCronJobName(task string) string {
	words := strings.Fields(task)
	if len(words) == 0 {
		return ""
	}
	parts := make([]string, 0, 4)
	for _, word := range words {
		word = strings.Map(func(r rune) rune {
			switch {
			case unicode.IsLetter(r), unicode.IsDigit(r):
				return unicode.ToLower(r)
			case r == '-' || r == '_':
				return r
			default:
				return -1
			}
		}, word)
		if word == "" {
			continue
		}
		parts = append(parts, word)
		if len(parts) == 4 {
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "-")
}

func (t *CronTool) delete(ctx context.Context, idOrName string, tctx *Context) (*Result, error) {
	if strings.TrimSpace(idOrName) == "" {
		return nil, fmt.Errorf("id is required for delete")
	}

	res, err := tctx.Store.ExecContext(ctx,
		`DELETE FROM cron_jobs WHERE id = ? OR name = ?`, idOrName, idOrName)
	if err != nil {
		return nil, fmt.Errorf("delete cron_job: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return &Result{Output: fmt.Sprintf("No cron job found with id or name %q", idOrName)}, nil
	}
	return &Result{Output: fmt.Sprintf("Deleted %d cron job(s) matching %q", affected, idOrName)}, nil
}
