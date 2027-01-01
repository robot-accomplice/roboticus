// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"roboticus/internal/testutil"
	"os"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Compose / Orchestrate subagent + skill tools
// ---------------------------------------------------------------------------

func TestComposeSubagentTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &ComposeSubagentTool{}

	result, err := tool.Execute(context.Background(), `{
		"name":"researcher",
		"display_name":"Researcher",
		"model":"ollama/phi4-mini:latest",
		"role":"subagent",
		"description":"Finds evidence",
		"fixed_skills":["search","summarize"],
		"fallback_models":["moonshot/kimi-k2-turbo-preview"],
		"enabled":true
	}`, &Context{Store: store, AgentName: "Duncan"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Created  bool `json:"created"`
		Subagent struct {
			Name        string   `json:"name"`
			DisplayName string   `json:"display_name"`
			Model       string   `json:"model"`
			FixedSkills []string `json:"fixed_skills"`
		} `json:"subagent"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Created || out.Subagent.Name != "researcher" || out.Subagent.DisplayName != "Researcher" || out.Subagent.Model != "ollama/phi4-mini:latest" {
		t.Fatalf("unexpected compose payload: %+v", out)
	}
	if len(out.Subagent.FixedSkills) != 2 {
		t.Fatalf("expected fixed skills, got %+v", out.Subagent.FixedSkills)
	}
}

func TestComposeSubagentTool_RejectsSubagentCaller(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model, role, enabled) VALUES ('sa-1', 'worker', 'ollama/phi4-mini:latest', 'subagent', 1)`); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}

	tool := &ComposeSubagentTool{}
	_, err := tool.Execute(context.Background(), `{"name":"new-worker","model":"ollama/phi4-mini:latest"}`, &Context{
		Store:     store,
		AgentName: "worker",
		AgentID:   "worker",
	})
	if err == nil || !strings.Contains(err.Error(), "subagents may not compose subagents directly") {
		t.Fatalf("expected orchestrator-only error, got %v", err)
	}
}

func TestComposeSkillTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	skillsDir := t.TempDir()
	tool := NewComposeSkillTool(skillsDir)

	result, err := tool.Execute(context.Background(), `{
		"name":"greeting_skill",
		"kind":"instruction",
		"description":"Greets politely",
		"content":"Say hello and offer help.",
		"triggers":["hello","hi"],
		"priority":7,
		"enabled":true
	}`, &Context{Store: store, AgentName: "Duncan"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Created bool `json:"created"`
		Skill   struct {
			Name       string   `json:"name"`
			Kind       string   `json:"kind"`
			Triggers   []string `json:"triggers"`
			SourcePath string   `json:"source_path"`
		} `json:"skill"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Created || out.Skill.Name != "greeting_skill" || out.Skill.Kind != "instruction" {
		t.Fatalf("unexpected compose payload: %+v", out)
	}
	if len(out.Skill.Triggers) != 2 {
		t.Fatalf("expected triggers, got %+v", out.Skill.Triggers)
	}
	if out.Skill.SourcePath == "" {
		t.Fatal("expected source_path in response")
	}
	data, err := os.ReadFile(out.Skill.SourcePath)
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	if !strings.Contains(string(data), "name: greeting_skill") {
		t.Fatalf("unexpected artifact:\n%s", string(data))
	}
}

func TestComposeSkillTool_RejectsSubagentCaller(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model, role, enabled) VALUES ('sa-1', 'worker', 'ollama/phi4-mini:latest', 'subagent', 1)`); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}

	tool := NewComposeSkillTool(t.TempDir())
	_, err := tool.Execute(context.Background(), `{"name":"helper","content":"do a thing"}`, &Context{
		Store:     store,
		AgentName: "worker",
		AgentID:   "worker",
	})
	if err == nil || !strings.Contains(err.Error(), "subagents may not compose skills directly") {
		t.Fatalf("expected orchestrator-only error, got %v", err)
	}
}

func TestOrchestrateSubagentsTool_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model, role, description, skills_json, enabled)
		 VALUES
		 ('sa-1', 'researcher', 'ollama/phi4-mini:latest', 'subagent', 'Finds evidence', '["research"]', 1),
		 ('sa-2', 'writer', 'ollama/phi4-mini:latest', 'subagent', 'Writes summaries', '["writing"]', 1)`); err != nil {
		t.Fatalf("seed subagents: %v", err)
	}

	tool := &OrchestrateSubagentsTool{}
	result, err := tool.Execute(context.Background(), `{
		"workflow_name":"Evidence sweep",
		"pattern":"fan_out_fan_in",
		"subtasks":[
			{"description":"Find source evidence","required_skills":["research"]},
			{"description":"Write final summary","required_skills":["writing"]}
		]
	}`, &Context{Store: store, AgentName: "Duncan"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var out struct {
		Created  bool `json:"created"`
		Workflow struct {
			WorkflowID  string `json:"workflow_id"`
			Assignments []struct {
				AssignedSubagent string `json:"assigned_subagent"`
			} `json:"assignments"`
		} `json:"workflow"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Created || out.Workflow.WorkflowID == "" || len(out.Workflow.Assignments) != 2 {
		t.Fatalf("unexpected orchestration payload: %+v", out)
	}
	if out.Workflow.Assignments[0].AssignedSubagent != "researcher" || out.Workflow.Assignments[1].AssignedSubagent != "writer" {
		t.Fatalf("unexpected assignments: %+v", out.Workflow.Assignments)
	}

	// #20: with no executor wired, the plan must reach a TERMINAL state — not sit
	// 'planned' forever (524 stuck rows on prod) — and the tool must report executed:false
	// so the agent does the subtasks itself instead of assuming a subagent ran.
	executed := true
	var note string
	_ = json.Unmarshal([]byte(result.Output), &struct {
		Executed *bool   `json:"executed"`
		Note     *string `json:"note"`
	}{Executed: &executed, Note: &note})
	if executed {
		t.Errorf("orchestrate-subagents must report executed:false (plan-only, no executor), got executed:true")
	}
	var planned int
	if err := store.QueryRowContext(context.Background(),
		`SELECT count(*) FROM agent_delegation_outcomes WHERE parent_task_id = ? AND status = 'planned'`,
		out.Workflow.WorkflowID).Scan(&planned); err != nil {
		t.Fatalf("count planned outcomes: %v", err)
	}
	if planned != 0 {
		t.Errorf("delegation outcomes must not be left 'planned' (#20), found %d still planned", planned)
	}
}

func TestOrchestrateSubagentsTool_RejectsSubagentCaller(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model, role, enabled) VALUES ('sa-1', 'worker', 'ollama/phi4-mini:latest', 'subagent', 1)`); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}

	tool := &OrchestrateSubagentsTool{}
	_, err := tool.Execute(context.Background(), `{
		"workflow_name":"Bad recursion",
		"subtasks":[{"description":"Do work"}]
	}`, &Context{Store: store, AgentName: "worker", AgentID: "worker"})
	if err == nil || !strings.Contains(err.Error(), "subagents may not orchestrate other subagents directly") {
		t.Fatalf("expected orchestrator-only error, got %v", err)
	}
}
