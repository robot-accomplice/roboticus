// Code organization: smoke test split by responsibility (~500-line cap).
package main

import (
	"context"
	"io"
	"testing"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline"
)

// TestSmoke_Discovery covers the public discovery + dashboard surfaces.
func TestSmoke_Discovery(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	// Health check (public).
	resp := get(t, client, base+"/api/health")
	assertStatus(t, resp, 200)
	body := readJSON(t, resp)
	if body["status"] != "ok" {
		t.Fatalf("health status = %v, want ok", body["status"])
	}
	if _, ok := body["providers"]; !ok {
		t.Fatal("health missing providers field")
	}
	t.Logf("PASS: health — status=%v, uptime=%v", body["status"], body["uptime"])

	// A2A agent card (public).
	resp = get(t, client, base+"/.well-known/agent.json")
	assertStatus(t, resp, 200)
	body = readJSON(t, resp)
	if body["name"] != "roboticus" {
		t.Fatalf("agent card name = %v", body["name"])
	}
	t.Logf("PASS: agent card — name=%v, version=%v", body["name"], body["version"])

	// Dashboard (authenticated) — should return HTML.
	resp = get(t, client, base+"/")
	assertStatus(t, resp, 200)
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if len(b) < 100 {
		t.Fatal("dashboard response too short")
	}
	t.Logf("PASS: dashboard — %d bytes", len(b))
}

// TestSmoke_RunPipelineWrapper verifies RunPipeline calls through the Runner
// interface correctly.
func TestSmoke_RunPipelineWrapper(t *testing.T) {
	env := newSmokeEnv(t)

	input := pipeline.Input{
		Content:   "ping",
		AgentID:   "runpipeline-test",
		AgentName: "test",
		Platform:  "api",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	outcome, err := pipeline.RunPipeline(ctx, env.pipe, pipeline.PresetAPI(), input)
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if outcome.SessionID == "" {
		t.Fatal("RunPipeline returned empty session")
	}
	t.Logf("PASS: RunPipeline wrapper — session=%s", outcome.SessionID)
}

// TestSmoke_MCPRegistry exercises the in-process MCP tool/resource registry.
func TestSmoke_MCPRegistry(t *testing.T) {
	reg := agenttools.NewRegistry()
	// Register a test tool via the standard interface.
	reg.Register(&echoTool{})

	mcp := reg.ExportToMcp()
	if mcp.ToolCount() != 1 {
		t.Fatalf("MCP tool count = %d, want 1", mcp.ToolCount())
	}
	tool := mcp.GetTool("echo")
	if tool == nil {
		t.Fatal("MCP tool 'echo' not found")
	}
	if tool.Description != "test echo tool" {
		t.Fatalf("MCP tool description = %q", tool.Description)
	}

	// Resources.
	mcp.RegisterResource(&agenttools.McpResource{
		URI:      "file:///workspace",
		Name:     "workspace",
		MimeType: "inode/directory",
	})
	if mcp.ResourceCount() != 1 {
		t.Fatalf("MCP resource count = %d, want 1", mcp.ResourceCount())
	}
	res := mcp.GetResource("file:///workspace")
	if res == nil {
		t.Fatal("MCP resource not found")
	}
	t.Logf("PASS: MCP registry — tools=%d, resources=%d", mcp.ToolCount(), mcp.ResourceCount())
}

// TestSmoke_DocsAndStatus covers the spec/docs/status/logs/ws-ticket surfaces.
func TestSmoke_DocsAndStatus(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/openapi.yaml")
	assertStatus(t, resp, 200)

	resp = get(t, client, base+"/api/docs")
	assertStatus(t, resp, 200)

	resp = get(t, client, base+"/api/agent/status")
	assertStatus(t, resp, 200)

	resp = get(t, client, base+"/api/logs")
	assertStatus(t, resp, 200)

	resp = post(t, client, base+"/api/ws-ticket", map[string]any{})
	assertStatus(t, resp, 200)
	t.Log("PASS: ws-ticket")
}
