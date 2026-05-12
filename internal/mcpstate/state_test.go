package mcpstate

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

func TestTestServerReturnsStructuredFailureFromSharedService(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.MCP.Servers = []core.MCPServerEntry{{
		Name:      "bad-server",
		Transport: "unsupported",
		Enabled:   true,
	}}

	result, err := TestServer(context.Background(), &cfg, "bad-server")
	if err != nil {
		t.Fatalf("TestServer returned error: %v", err)
	}
	if result["ok"] != false {
		t.Fatalf("ok = %v, want false", result["ok"])
	}
	if result["name"] != "bad-server" {
		t.Fatalf("name = %v, want bad-server", result["name"])
	}
	if result["error"] == "" {
		t.Fatalf("error missing from structured failure: %#v", result)
	}
}

func TestRefreshToolsClassifiesUnavailableRuntime(t *testing.T) {
	_, err := RefreshTools(context.Background(), nil, nil, "server")
	if !errors.Is(err, ErrMCPUnavailable) {
		t.Fatalf("err = %v, want ErrMCPUnavailable", err)
	}
}

func TestRefreshToolsClassifiesDisconnectedServer(t *testing.T) {
	_, err := RefreshTools(context.Background(), mcp.NewConnectionManager(), nil, "server")
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("err = %v, want ErrNotConnected", err)
	}
}
