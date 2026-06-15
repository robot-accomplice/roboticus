// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"roboticus/testutil"
	"runtime"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// RuntimeContextTool
// ---------------------------------------------------------------------------

func TestRuntimeContextTool_OutputContainsFields(t *testing.T) {
	workspace := t.TempDir()
	allowedRoot := testPathInside(t, workspace, "allowed")
	tool := &RuntimeContextTool{}
	tctx := &Context{
		AgentID:      "agent-123",
		SessionID:    "session-456",
		Workspace:    workspace,
		Channel:      "telegram",
		AllowedPaths: []string{allowedRoot},
	}
	result, err := tool.Execute(context.Background(), `{}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, want := range []string{"agent-123", "session-456", workspace, "telegram", allowedRoot} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("output missing %q", want)
		}
	}
}

// ---------------------------------------------------------------------------
// shellCommand
// ---------------------------------------------------------------------------

func TestShellCommand(t *testing.T) {
	name, args := shellCommand("echo hello")
	wantName := "sh"
	wantFlag := "-c"
	if runtime.GOOS == "windows" {
		wantName = "cmd"
		wantFlag = "/C"
	}
	if name != wantName {
		t.Errorf("name = %q, want %s", name, wantName)
	}
	if len(args) != 2 || args[0] != wantFlag || args[1] != "echo hello" {
		t.Errorf("args = %v", args)
	}
}

// ---------------------------------------------------------------------------
// IntrospectionTool
// ---------------------------------------------------------------------------

func TestIntrospectionTool_AllAspects(t *testing.T) {
	tool := NewIntrospectionTool("TestBot", "1.0.0", func() []string {
		return []string{"echo", "bash", "read_file"}
	})

	if tool.Name() != "introspect" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Risk() != RiskSafe {
		t.Errorf("risk = %v", tool.Risk())
	}

	schema := tool.ParameterSchema()
	var parsed map[string]any
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("invalid schema JSON: %v", err)
	}

	// Test "all" aspect (default)
	result, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("execute all: %v", err)
	}
	for _, want := range []string{"Capabilities", "Available Tools", "Runtime", "Memory Tiers"} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("output missing section %q", want)
		}
	}
	if !strings.Contains(result.Output, "TestBot") {
		t.Error("output should contain agent name")
	}
	if !strings.Contains(result.Output, "echo") {
		t.Error("output should list echo tool")
	}
}

func TestIntrospectionTool_IndividualAspects(t *testing.T) {
	tool := NewIntrospectionTool("Bot", "2.0", func() []string { return []string{"x"} })

	aspects := []struct {
		input    string
		contains string
	}{
		{`{"aspect":"capabilities"}`, "Capabilities"},
		{`{"aspect":"tools"}`, "Available Tools"},
		{`{"aspect":"runtime"}`, "Runtime"},
		{`{"aspect":"memory"}`, "Memory Tiers"},
	}

	for _, tc := range aspects {
		t.Run(tc.contains, func(t *testing.T) {
			result, err := tool.Execute(context.Background(), tc.input, &Context{})
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !strings.Contains(result.Output, tc.contains) {
				t.Errorf("output should contain %q", tc.contains)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// MemoryStatsTool
// ---------------------------------------------------------------------------

func TestMemoryStatsTool_Properties(t *testing.T) {
	tool := &MemoryStatsTool{}
	if tool.Name() != "get_memory_stats" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Risk() != RiskSafe {
		t.Errorf("risk = %v", tool.Risk())
	}

	schema := tool.ParameterSchema()
	var parsed map[string]any
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("invalid schema JSON: %v", err)
	}
}

func TestMemoryStatsTool_NoStore(t *testing.T) {
	tool := &MemoryStatsTool{}
	_, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "database store not available") {
		t.Errorf("expected store error, got: %v", err)
	}
}

func TestMemoryStatsTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &MemoryStatsTool{}
	tctx := &Context{Store: store, SessionID: "test-session"}

	result, err := tool.Execute(context.Background(), `{}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var stats []struct {
		Tier  string `json:"tier"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(result.Output), &stats); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(stats) != 6 {
		t.Errorf("expected 6 tiers, got %d", len(stats))
	}
}

func TestMemoryStatsTool_WithSessionID(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &MemoryStatsTool{}
	tctx := &Context{Store: store, SessionID: "default-session"}

	// Pass explicit session_id
	result, err := tool.Execute(context.Background(), `{"session_id":"custom-session"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output == "" {
		t.Error("empty output")
	}
}

func TestSubagentRosterTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents
		    (id, name, display_name, model, role, description, skills_json, fallback_models_json, enabled, session_count, last_used_at)
		  VALUES
		    ('sa-1', 'researcher', 'Researcher', 'ollama/phi4-mini:latest', 'researcher', 'Finds evidence',
		     '["search","synthesis"]', '["moonshot/kimi-k2-turbo-preview"]', 1, 4, '2026-04-20T12:00:00Z')`); err != nil {
		t.Fatalf("insert subagent: %v", err)
	}

	tool := &SubagentRosterTool{}
	result, err := tool.Execute(context.Background(), `{}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Subagents []struct {
			Name           string   `json:"name"`
			DisplayName    string   `json:"display_name"`
			Model          string   `json:"model"`
			Role           string   `json:"role"`
			FixedSkills    []string `json:"fixed_skills"`
			FallbackModels []string `json:"fallback_models"`
			Enabled        bool     `json:"enabled"`
		} `json:"subagents"`
		Count   int `json:"count"`
		Enabled int `json:"enabled_count"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Count != 1 || out.Enabled != 1 {
		t.Fatalf("counts = %+v", out)
	}
	if len(out.Subagents) != 1 || out.Subagents[0].Name != "researcher" {
		t.Fatalf("subagents = %+v", out.Subagents)
	}
	if len(out.Subagents[0].FixedSkills) != 2 || len(out.Subagents[0].FallbackModels) != 1 {
		t.Fatalf("expected parsed JSON arrays, got %+v", out.Subagents[0])
	}
}

func TestAvailableSkillsTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills
		    (id, name, kind, description, source_path, content_hash, triggers_json, tool_chain_json, enabled, risk_level, version, author, registry_source, usage_count, last_used_at)
		  VALUES
		    ('sk-1', 'research-skill', 'structured', 'Research helper', '/tmp/research.md', 'abc123',
		     '["research","investigate"]', '["search_memories","graph_query"]', 1, 'Caution', '1.2.3', 'local', 'local', 7, '2026-04-20T12:00:00Z')`); err != nil {
		t.Fatalf("insert skill: %v", err)
	}

	tool := &AvailableSkillsTool{}
	result, err := tool.Execute(context.Background(), `{}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Skills []struct {
			Name      string   `json:"name"`
			Kind      string   `json:"kind"`
			Triggers  []string `json:"triggers"`
			ToolChain []string `json:"tool_chain"`
			Enabled   bool     `json:"enabled"`
		} `json:"skills"`
		Count   int `json:"count"`
		Enabled int `json:"enabled_count"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Count != 1 || out.Enabled != 1 {
		t.Fatalf("counts = %+v", out)
	}
	if len(out.Skills) != 1 || out.Skills[0].Name != "research-skill" {
		t.Fatalf("skills = %+v", out.Skills)
	}
	if len(out.Skills[0].Triggers) != 2 || len(out.Skills[0].ToolChain) != 2 {
		t.Fatalf("expected parsed trigger/tool arrays, got %+v", out.Skills[0])
	}
}

func TestTaskStatusTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO tasks (id, title, description, status, priority, source)
		 VALUES ('task-1', 'Delegated', 'desc', 'in_progress', 1, '{"kind":"delegated"}')`); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO task_events (id, task_id, assigned_to, event_type, payload_json)
		 VALUES ('ev-1', 'task-1', 'scribe', 'started', '{}')`); err != nil {
		t.Fatalf("seed task event: %v", err)
	}

	tool := &TaskStatusTool{}
	result, err := tool.Execute(context.Background(), `{"task_id":"task-1"}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Found bool `json:"found"`
		Task  struct {
			Task struct {
				ID         string `json:"id"`
				AssignedTo string `json:"assigned_to"`
			} `json:"task"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Found {
		t.Fatal("expected found=true")
	}
	if out.Task.Task.ID != "task-1" || out.Task.Task.AssignedTo != "scribe" {
		t.Fatalf("unexpected task payload: %+v", out.Task.Task)
	}
}

func TestListOpenTasksTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO tasks (id, title, status) VALUES ('task-open', 'Open', 'pending'), ('task-closed', 'Closed', 'failed')`); err != nil {
		t.Fatalf("seed tasks: %v", err)
	}

	tool := &ListOpenTasksTool{}
	result, err := tool.Execute(context.Background(), `{"limit":10}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Count int `json:"count"`
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Count != 1 || len(out.Tasks) != 1 || out.Tasks[0].ID != "task-open" {
		t.Fatalf("unexpected open task payload: %+v", out)
	}
}

func TestRetryTaskTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO tasks (id, title, status) VALUES ('task-1', 'Retry Me', 'failed')`); err != nil {
		t.Fatalf("seed task: %v", err)
	}

	tool := &RetryTaskTool{}
	result, err := tool.Execute(context.Background(), `{"task_id":"task-1","reason":"proof gap"}`, &Context{Store: store, AgentName: "Duncan"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Found       bool   `json:"found"`
		Updated     bool   `json:"updated"`
		PriorStatus string `json:"prior_status"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Found || !out.Updated || out.PriorStatus != "failed" {
		t.Fatalf("unexpected retry payload: %+v", out)
	}
}
