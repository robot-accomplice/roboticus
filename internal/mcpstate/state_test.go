package mcpstate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

func TestReadCatalogFetchesConfiguredRegistries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/registry/mcp-servers.json" {
			t.Fatalf("path = %q, want /registry/mcp-servers.json", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"servers": []map[string]any{{
				"id":          "filesystem",
				"name":        "Filesystem",
				"description": "Local file server",
				"category":    "local",
				"transport":   "stdio",
				"command":     "npx",
				"args":        []string{"-y", "@modelcontextprotocol/server-filesystem"},
				"env":         map[string]string{"ROOT": ""},
				"setup_notes": "Choose an allowed root.",
			}},
		})
	}))
	defer server.Close()

	cfg := core.DefaultConfig()
	cfg.Update.Registries = []string{server.URL + "/registry"}

	result := ReadCatalog(context.Background(), &cfg)
	servers := result["servers"].([]map[string]any)
	if len(servers) != 1 {
		t.Fatalf("servers len = %d, want 1", len(servers))
	}
	if servers[0]["id"] != "filesystem" || servers[0]["registry_label"] == "" {
		t.Fatalf("catalog row missing normalized fields: %#v", servers[0])
	}
	statuses := result["status"].([]map[string]any)
	if len(statuses) != 1 || statuses[0]["state"] != "available" {
		t.Fatalf("status = %#v, want one available registry", statuses)
	}
}

func TestReadCatalogFallsBackToNameWhenCatalogIDMissing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"servers": []map[string]any{{
				"name":      "Filesystem",
				"transport": "stdio",
			}},
		})
	}))
	defer server.Close()

	cfg := core.DefaultConfig()
	cfg.Update.Registries = []string{server.URL}

	result := ReadCatalog(context.Background(), &cfg)
	servers := result["servers"].([]map[string]any)
	if len(servers) != 1 {
		t.Fatalf("servers len = %d, want 1", len(servers))
	}
	if servers[0]["id"] != "Filesystem" || servers[0]["configured_name"] != "Filesystem" {
		t.Fatalf("catalog row did not fall back to name: %#v", servers[0])
	}
}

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
