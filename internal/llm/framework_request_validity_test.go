package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// These tests are the deterministic reproduction for the Defect-B "framework
// builds an invalid request" 400s (cron schema with a top-level allOf; an
// assistant tool_calls that no tool result pairs). Rather than infer the root
// from a soak taxonomy, they drive the REAL prepareRequest path with the exact
// problematic shapes and assert the marshaled bytes the provider would receive
// are valid. A regression here is a framework-authored 400 — the precise class
// recordFailedAttempt now captures the request bytes for (self-contained
// failure record), so any future occurrence is provable from recorded state.

// cronShapedToolSchema mirrors internal/agent/tools CronTool.ParameterSchema():
// a top-level "allOf" of if/then conditionals. internal/agent/tools imports
// internal/llm, so this same-package test cannot import the real tool without a
// cycle; the schema SHAPE (top-level allOf) is what the prepare path must strip,
// and that is exactly what is reproduced here.
const cronShapedToolSchema = `{
	"type": "object",
	"properties": {
		"action": {"type": "string", "enum": ["create", "update", "delete", "list"]},
		"schedule": {"type": "string"},
		"task": {"type": "string"},
		"id": {"type": "string"}
	},
	"required": ["action"],
	"allOf": [
		{"if": {"properties": {"action": {"const": "create"}}}, "then": {"required": ["schedule", "task"]}},
		{"if": {"properties": {"action": {"const": "update"}}}, "then": {"required": ["id"]}},
		{"if": {"properties": {"action": {"const": "delete"}}}, "then": {"required": ["id"]}}
	]
}`

func TestPrepareRequest_StripsTopLevelAllOfFromToolSchema(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model:      "deepseek-v4-flash",
		ToolChoice: ToolChoiceAuto,
		Messages:   []Message{{Role: "user", Content: "schedule a daily summary"}},
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "cron",
				Description: "schedule recurring tasks",
				Parameters:  json.RawMessage(cronShapedToolSchema),
			},
		}},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}

	// Locate the marshaled tool's parameter schema and assert the OpenAI-rejected
	// top-level keywords are gone. Providers reject top-level allOf/anyOf/oneOf/not
	// in function parameters with a 400 invalid_request — the framework must strip
	// them before the call, not after the rejection cascades down the chain.
	var payload struct {
		Tools []struct {
			Function struct {
				Parameters map[string]any `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(prepared.body, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if len(payload.Tools) != 1 {
		t.Fatalf("want 1 tool in payload, got %d", len(payload.Tools))
	}
	params := payload.Tools[0].Function.Parameters
	for _, banned := range []string{"allOf", "anyOf", "oneOf", "not"} {
		if _, present := params[banned]; present {
			t.Fatalf("top-level %q survived into provider payload (framework-built 400): %s", banned, prepared.body)
		}
	}
	// The action enum is NESTED under properties — it must be preserved; only
	// TOP-LEVEL disallowed keywords are stripped.
	props, _ := params["properties"].(map[string]any)
	if _, ok := props["action"]; !ok {
		t.Fatalf("nested properties.action was lost during normalization: %s", prepared.body)
	}
}

// TestPrepareRequest_NoOrphanedToolCallsWhenToolsPresent proves the orphan guard
// holds even on a tool-use turn (DisableStructuredToolHistory is false because
// tools are selected): an assistant tool_calls with no paired tool result must be
// downgraded to a transcript, never emitted as a structured tool_calls the
// provider would reject ("an assistant message with tool_calls must be followed
// by tool messages"). The existing no-tools test covers the DisableStructured
// path; this covers the tools-present, unpaired path.
func TestPrepareRequest_NoOrphanedToolCallsWhenToolsPresent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model:      "deepseek-v4-flash",
		ToolChoice: ToolChoiceAuto,
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "glob_files", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		}},
		Messages: []Message{
			{Role: "user", Content: "find the configs"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID: "call_glob", Type: "function",
					Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"*.toml"}`},
				}},
			},
			// No tool result follows — the prior turn was interrupted. The orphan
			// must not reach the provider as structured tool_calls.
			{Role: "user", Content: "actually, never mind — what time is it?"},
		},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	if strings.Contains(string(prepared.body), `"tool_calls"`) {
		t.Fatalf("orphaned tool_calls reached provider payload (framework-built 400): %s", prepared.body)
	}
}
