// Code organization: part of package tools, split from introspection.go (~500-line cap).

package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"roboticus/internal/db"
	"strings"
)

// --- MemoryStatsTool ---

// MemoryStatsTool returns counts from each memory tier table.
type MemoryStatsTool struct{}

func (t *MemoryStatsTool) Name() string        { return "get_memory_stats" }
func (t *MemoryStatsTool) Description() string { return "Get row counts for each memory tier." }
func (t *MemoryStatsTool) Risk() RiskLevel     { return RiskSafe }
func (t *MemoryStatsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"session_id": {"type": "string", "description": "Optional session ID to scope working memory counts"}
		}
	}`)
}

func (t *MemoryStatsTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal([]byte(params), &args)

	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	type tierCount struct {
		Name      string  `json:"tier"`
		Count     int     `json:"count"`
		BudgetPct float64 `json:"budget_pct,omitempty"`
	}

	tiers := []struct {
		name  string
		query string
	}{
		{"working_memory", "SELECT COUNT(*) FROM working_memory"},
		{"episodic_memory", "SELECT COUNT(*) FROM episodic_memory"},
		{"semantic_memory", "SELECT COUNT(*) FROM semantic_memory"},
		{"procedural_memory", "SELECT COUNT(*) FROM procedural_memory"},
		{"relationship_memory", "SELECT COUNT(*) FROM relationship_memory"},
		{"knowledge_facts", "SELECT COUNT(*) FROM knowledge_facts"},
	}

	// If a session_id is provided, scope working_memory to that session.
	sessionID := args.SessionID
	if sessionID == "" {
		sessionID = tctx.SessionID
	}

	var results []tierCount
	for _, tier := range tiers {
		var count int
		query := tier.query
		var scanArgs []any

		if tier.name == "working_memory" && sessionID != "" {
			query = "SELECT COUNT(*) FROM working_memory WHERE session_id = ?"
			scanArgs = append(scanArgs, sessionID)
		}

		var err error
		if len(scanArgs) > 0 {
			err = tctx.Store.QueryRowContext(ctx, query, scanArgs...).Scan(&count)
		} else {
			err = tctx.Store.QueryRowContext(ctx, query).Scan(&count)
		}
		if err != nil {
			// Table may not exist yet; treat as zero.
			count = 0
		}
		budgetPct := 0.0
		if tctx.MemoryBudgets != nil {
			budgetPct = tctx.MemoryBudgets[tier.name]
		}
		results = append(results, tierCount{Name: tier.name, Count: count, BudgetPct: budgetPct})
	}

	data, err := json.Marshal(results)
	if err != nil {
		return nil, fmt.Errorf("marshal stats: %w", err)
	}
	return &Result{Output: string(data)}, nil
}

// --- ChannelHealthTool ---

// ChannelHealthTool returns health status for all registered channel adapters.
// Matches Rust's GetChannelHealthTool.
type ChannelHealthTool struct{}

func (t *ChannelHealthTool) Name() string { return "get_channel_health" }

// ParallelSafe opts this read-only tool in to concurrent execution within one model response.
func (t *ChannelHealthTool) ParallelSafe() bool { return true }
func (t *ChannelHealthTool) Description() string {
	return "Get the health, connection, and configuration status of all registered channel adapters and messaging integrations (Telegram, Discord, Signal, Email, etc.). Use this to check whether integrations/channels are healthy, connected, and configured."
}
func (t *ChannelHealthTool) Risk() RiskLevel { return RiskSafe }
func (t *ChannelHealthTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {}}`)
}

func (t *ChannelHealthTool) Execute(ctx context.Context, _ string, tctx *Context) (*Result, error) {
	if tctx.Store == nil {
		return &Result{Output: "no channel data available"}, nil
	}

	// Query channel status from the channels status table if it exists,
	// or return basic counts from sessions scoped to each platform.
	rows, err := tctx.Store.QueryContext(ctx,
		`SELECT
			CASE
				WHEN scope_key LIKE 'telegram:%' OR scope_key LIKE 'peer:telegram:%' THEN 'telegram'
				WHEN scope_key LIKE 'discord:%' THEN 'discord'
				WHEN scope_key LIKE 'slack:%' THEN 'slack'
				WHEN scope_key LIKE 'signal:%' OR scope_key LIKE 'peer:signal:%' THEN 'signal'
				WHEN scope_key LIKE 'email:%' THEN 'email'
				WHEN scope_key LIKE 'api:%' THEN 'api'
				ELSE 'other'
			END as channel,
			COUNT(*) as sessions,
			MAX(updated_at) as last_activity_ms
		FROM sessions
		WHERE status = 'active'
		GROUP BY channel
		ORDER BY sessions DESC`)
	if err != nil {
		return &Result{Output: "failed to query channel health"}, nil
	}
	defer func() { _ = rows.Close() }()

	type channelStat struct {
		Channel      string `json:"channel"`
		Sessions     int    `json:"active_sessions"`
		LastActivity string `json:"last_activity"`
	}
	var stats []channelStat
	for rows.Next() {
		var s channelStat
		// sessions.updated_at is INTEGER epoch ms since migration 199. Scanned straight into a
		// string it reaches the caller as the raw digits instead of a readable time. MAX is NULL
		// when every row in the group has a NULL updated_at, so the scan target is nullable.
		var lastActivityMs sql.NullInt64
		if rows.Scan(&s.Channel, &s.Sessions, &lastActivityMs) == nil {
			if lastActivityMs.Valid {
				s.LastActivity = db.EpochMsText(&lastActivityMs.Int64)
			}
			stats = append(stats, s)
		}
	}
	data, _ := json.Marshal(stats)
	return &Result{Output: string(data)}, nil
}

// --- SubagentStatusTool ---

// SubagentStatusTool returns the status of all registered subagents.
// Matches Rust's GetSubagentStatusTool.
type SubagentStatusTool struct{}

func (t *SubagentStatusTool) Name() string { return "get_subagent_status" }
func (t *SubagentStatusTool) Description() string {
	return "Get status of all registered subagents including their model, role, and activity."
}
func (t *SubagentStatusTool) Risk() RiskLevel { return RiskSafe }
func (t *SubagentStatusTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {}}`)
}

func (t *SubagentStatusTool) Execute(ctx context.Context, _ string, tctx *Context) (*Result, error) {
	if tctx.Store == nil {
		return &Result{Output: "no subagent data available"}, nil
	}

	rows, err := tctx.Store.QueryContext(ctx,
		`SELECT name, COALESCE(display_name, name), model, role, enabled,
			session_count, COALESCE(last_used_at, 'never')
		 FROM sub_agents ORDER BY name`)
	if err != nil {
		return &Result{Output: "failed to query subagents"}, nil
	}
	defer func() { _ = rows.Close() }()

	type openTask struct {
		ID     string `json:"id"`
		Title  string `json:"title"`
		Status string `json:"status"`
	}
	type agentStatus struct {
		Name         string     `json:"name"`
		DisplayName  string     `json:"display_name"`
		Model        string     `json:"model"`
		Role         string     `json:"role"`
		Enabled      bool       `json:"enabled"`
		SessionCount int        `json:"session_count"`
		LastUsed     string     `json:"last_used"`
		OpenTasks    []openTask `json:"open_tasks,omitempty"`
	}
	var agents []agentStatus
	for rows.Next() {
		var a agentStatus
		if rows.Scan(&a.Name, &a.DisplayName, &a.Model, &a.Role, &a.Enabled, &a.SessionCount, &a.LastUsed) == nil {
			agents = append(agents, a)
		}
	}

	// Query open delegated tasks through the shared lifecycle repository instead
	// of maintaining a status-sidecar interpretation here.
	var tasks []openTask
	lifecycleRepo := db.NewDelegatedTaskLifecycleRepository(tctx.Store)
	openTasks, err := lifecycleRepo.ListOpen(ctx, 50)
	if err == nil {
		for _, task := range openTasks {
			tasks = append(tasks, openTask{ID: task.ID, Title: task.Title, Status: task.Status})
		}
	}

	result := struct {
		Agents []agentStatus `json:"agents"`
		Tasks  []openTask    `json:"open_tasks,omitempty"`
	}{
		Agents: agents,
		Tasks:  tasks,
	}
	data, _ := json.Marshal(result)
	return &Result{Output: string(data)}, nil
}

// --- SubagentRosterTool ---

// SubagentRosterTool exposes the configured subagent roster as a first-class
// live-path operational tool instead of relying on prompt-side capability
// snapshots or admin-only surfaces.
type SubagentRosterTool struct{}

func (t *SubagentRosterTool) Name() string { return "list-subagent-roster" }
func (t *SubagentRosterTool) Description() string {
	return "List the configured subagent roster with role, model, enabled status, fixed skills, fallback models, and usage metadata."
}
func (t *SubagentRosterTool) Risk() RiskLevel { return RiskSafe }
func (t *SubagentRosterTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

func (t *SubagentRosterTool) Execute(ctx context.Context, _ string, tctx *Context) (*Result, error) {
	if tctx.Store == nil {
		return &Result{Output: "no subagent roster available"}, nil
	}

	rows, err := tctx.Store.QueryContext(ctx,
		`SELECT name, COALESCE(display_name, name), model, role, COALESCE(description, ''),
		        skills_json, fallback_models_json, enabled, session_count, COALESCE(last_used_at, 'never')
		   FROM sub_agents
		  ORDER BY enabled DESC, name ASC`)
	if err != nil {
		return &Result{Output: "failed to query subagent roster"}, nil
	}
	defer func() { _ = rows.Close() }()

	type subagentRosterEntry struct {
		Name           string   `json:"name"`
		DisplayName    string   `json:"display_name"`
		Model          string   `json:"model"`
		Role           string   `json:"role"`
		Description    string   `json:"description,omitempty"`
		FixedSkills    []string `json:"fixed_skills,omitempty"`
		FallbackModels []string `json:"fallback_models,omitempty"`
		Enabled        bool     `json:"enabled"`
		SessionCount   int      `json:"session_count"`
		LastUsedAt     string   `json:"last_used_at"`
	}

	var roster []subagentRosterEntry
	for rows.Next() {
		var entry subagentRosterEntry
		var skillsJSON, fallbackJSON string
		if err := rows.Scan(
			&entry.Name,
			&entry.DisplayName,
			&entry.Model,
			&entry.Role,
			&entry.Description,
			&skillsJSON,
			&fallbackJSON,
			&entry.Enabled,
			&entry.SessionCount,
			&entry.LastUsedAt,
		); err == nil {
			_ = json.Unmarshal([]byte(skillsJSON), &entry.FixedSkills)
			_ = json.Unmarshal([]byte(fallbackJSON), &entry.FallbackModels)
			roster = append(roster, entry)
		}
	}

	out := struct {
		Subagents []subagentRosterEntry `json:"subagents"`
		Count     int                   `json:"count"`
		Enabled   int                   `json:"enabled_count"`
	}{
		Subagents: roster,
		Count:     len(roster),
	}
	for _, entry := range roster {
		if entry.Enabled {
			out.Enabled++
		}
	}

	data, _ := json.Marshal(out)
	return &Result{Output: string(data)}, nil
}

// --- AvailableSkillsTool ---

// AvailableSkillsTool exposes the skill inventory on the live runtime tool
// surface so orchestrators can inspect what skills exist without depending on
// admin routes or prompt-side snapshots.
type AvailableSkillsTool struct{}

func (t *AvailableSkillsTool) Name() string { return "list-available-skills" }
func (t *AvailableSkillsTool) Description() string {
	return "List available skills as a terse index (id + short brief) to stay prompt-budget-lean. Pass {\"skill\":\"<id>\"} to lazily activate the full description, triggers, tool chain, risk level, source, and usage metadata for that one skill."
}
func (t *AvailableSkillsTool) Risk() RiskLevel { return RiskSafe }
func (t *AvailableSkillsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"skill":{"type":"string","description":"Optional skill name/id to retrieve full detail for; omit for the terse index"}}}`)
}

// skillBriefMaxWords caps the terse brief derived from a skill description so
// the index stays prompt-budget-lean (F16). Centralized to avoid a magic
// number and to keep the brief width consistent.
const skillBriefMaxWords = 7

// briefFromDescription derives a 3-7 word brief from a skill description by
// taking the first sentence/clause and truncating it to skillBriefMaxWords.
// It never fabricates text: the brief is always a prefix of the real
// description.
func briefFromDescription(description string) string {
	trimmed := strings.TrimSpace(description)
	if trimmed == "" {
		return ""
	}
	// First sentence/clause: cut at the earliest sentence or clause boundary.
	if idx := strings.IndexAny(trimmed, ".;:\n"); idx > 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	words := strings.Fields(trimmed)
	if len(words) > skillBriefMaxWords {
		words = words[:skillBriefMaxWords]
	}
	return strings.Join(words, " ")
}

func (t *AvailableSkillsTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if tctx.Store == nil {
		return &Result{Output: "no skill inventory available"}, nil
	}

	var args struct {
		Skill string `json:"skill"`
	}
	_ = json.Unmarshal([]byte(params), &args)
	if strings.TrimSpace(args.Skill) != "" {
		return t.lazyDetail(ctx, strings.TrimSpace(args.Skill), tctx)
	}

	rows, err := tctx.Store.QueryContext(ctx,
		`SELECT name, COALESCE(description, ''), enabled
		   FROM skills
		  ORDER BY enabled DESC, name ASC`)
	if err != nil {
		return &Result{Output: "failed to query skills"}, nil
	}
	defer func() { _ = rows.Close() }()

	type skillIndexEntry struct {
		ID      string `json:"id"`
		Brief   string `json:"brief"`
		Enabled bool   `json:"enabled"`
	}

	var skills []skillIndexEntry
	enabledCount := 0
	for rows.Next() {
		var name, description string
		var enabled bool
		if err := rows.Scan(&name, &description, &enabled); err != nil {
			return nil, fmt.Errorf("scan skill row: %w", err)
		}
		skills = append(skills, skillIndexEntry{
			ID:      name,
			Brief:   briefFromDescription(description),
			Enabled: enabled,
		})
		if enabled {
			enabledCount++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate skill rows: %w", err)
	}

	out := struct {
		Skills  []skillIndexEntry `json:"skills"`
		Count   int               `json:"count"`
		Enabled int               `json:"enabled_count"`
		Hint    string            `json:"hint"`
	}{
		Skills:  skills,
		Count:   len(skills),
		Enabled: enabledCount,
		Hint:    "call list-available-skills with {\"skill\":\"<id>\"} for full detail",
	}

	data, _ := json.Marshal(out)
	return &Result{Output: string(data)}, nil
}

// lazyDetail returns the full record for a single named skill so the model can
// activate the verbose description only when it actually needs it, keeping the
// default index terse.
func (t *AvailableSkillsTool) lazyDetail(ctx context.Context, name string, tctx *Context) (*Result, error) {
	type availableSkill struct {
		Name           string   `json:"name"`
		Kind           string   `json:"kind"`
		Description    string   `json:"description,omitempty"`
		Enabled        bool     `json:"enabled"`
		RiskLevel      string   `json:"risk_level"`
		Version        string   `json:"version"`
		Author         string   `json:"author"`
		RegistrySource string   `json:"registry_source"`
		Triggers       []string `json:"triggers,omitempty"`
		ToolChain      []string `json:"tool_chain,omitempty"`
		UsageCount     int      `json:"usage_count"`
		LastUsedAt     string   `json:"last_used_at"`
	}

	var skill availableSkill
	var triggersJSON, chainJSON string
	err := tctx.Store.QueryRowContext(ctx,
		`SELECT name, kind, COALESCE(description, ''), enabled,
		        COALESCE(risk_level, 'Caution'),
		        COALESCE(version, '0.0.0'),
		        COALESCE(author, 'local'),
		        COALESCE(registry_source, 'local'),
		        COALESCE(triggers_json, '[]'),
		        COALESCE(tool_chain_json, '[]'),
		        usage_count,
		        COALESCE(last_used_at, 'never')
		   FROM skills
		  WHERE name = ?`, name).Scan(
		&skill.Name,
		&skill.Kind,
		&skill.Description,
		&skill.Enabled,
		&skill.RiskLevel,
		&skill.Version,
		&skill.Author,
		&skill.RegistrySource,
		&triggersJSON,
		&chainJSON,
		&skill.UsageCount,
		&skill.LastUsedAt,
	)
	if err != nil {
		return &Result{Output: fmt.Sprintf(`{"error":"skill not found","skill":%q}`, name)}, nil
	}
	// Activating a skill's full detail by name is how the agent pulls a skill in to
	// follow it — the dominant use path for instruction/knowledge skills, which the
	// per-turn best-match (TryMatch) recorder never sees. Credit usage here so
	// last_used_at reflects reality and the mechanic does not false-flag actively
	// used skills as stale detritus. Best-effort: a failed telemetry write must never
	// break the detail the model asked for.
	_ = db.NewSkillsRepository(tctx.Store).TouchSkillUsage(ctx, name)
	_ = json.Unmarshal([]byte(triggersJSON), &skill.Triggers)
	_ = json.Unmarshal([]byte(chainJSON), &skill.ToolChain)

	data, _ := json.Marshal(skill)
	return &Result{Output: string(data)}, nil
}
