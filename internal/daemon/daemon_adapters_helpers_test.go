// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type executableProbeTool struct {
	name     string
	resolved string
	err      error
}

func (t *executableProbeTool) Name() string { return t.name }

func (t *executableProbeTool) Description() string { return "test executable-backed tool" }

func (t *executableProbeTool) Risk() tools.RiskLevel { return tools.RiskCaution }

func (t *executableProbeTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}

func (t *executableProbeTool) Execute(context.Context, string, *tools.Context) (*tools.Result, error) {
	return &tools.Result{Output: "ok"}, nil
}

func (t *executableProbeTool) ResolveExecutable() (string, error) {
	return t.resolved, t.err
}

func (t *executableProbeTool) WithResolvedExecutable(path string) tools.Tool {
	clone := *t
	clone.resolved = path
	return &clone
}

func toolDefNames(defs []llm.ToolDef) []string {
	out := make([]string, 0, len(defs))
	for _, def := range defs {
		out = append(out, def.Function.Name)
	}
	return out
}

type stubTool struct {
	name        string
	description string
}

func (t stubTool) Name() string { return t.name }

func (t stubTool) Description() string { return t.description }

func (t stubTool) Risk() tools.RiskLevel { return tools.RiskSafe }

func (t stubTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

func (t stubTool) Execute(context.Context, string, *tools.Context) (*tools.Result, error) {
	return &tools.Result{Output: "ok"}, nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// failTool is a test tool that always returns an error.
type failTool struct{}

func (f *failTool) Name() string                     { return "fail" }
func (f *failTool) Description() string              { return "always fails" }
func (f *failTool) Risk() tools.RiskLevel            { return tools.RiskSafe }
func (f *failTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{}`) }
func (f *failTool) Execute(_ context.Context, _ string, _ *tools.Context) (*tools.Result, error) {
	return nil, fmt.Errorf("intentional failure")
}

// nilResultTool returns nil result (no output).
type nilResultTool struct{}

func (n *nilResultTool) Name() string                     { return "noop" }
func (n *nilResultTool) Description() string              { return "no-op" }
func (n *nilResultTool) Risk() tools.RiskLevel            { return tools.RiskSafe }
func (n *nilResultTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{}`) }
func (n *nilResultTool) Execute(_ context.Context, _ string, _ *tools.Context) (*tools.Result, error) {
	return nil, nil
}
