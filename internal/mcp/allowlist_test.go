package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The claude-vault server entry as configured on the live instance on 2026-12-05: the
// secure-filesystem-server, limited to its nine read tools.
var recordedVaultAllowlist = []string{
	"read_file", "read_text_file", "read_multiple_files", "list_directory",
	"list_directory_with_sizes", "directory_tree", "search_files", "get_file_info",
	"list_allowed_directories",
}

const (
	recordedFSServerEnv  = "ROBOTICUS_MCP_RECORDED_FS_SERVER"
	recordedFSCallLogEnv = "ROBOTICUS_MCP_RECORDED_FS_CALL_LOG"
)

// TestMCPRecordedFSServerProcess is a stdio MCP server, run as a child of the test binary. It
// answers tools/list with the exact reply of @modelcontextprotocol/server-filesystem 2.4.2 and
// appends the name of every tools/call it receives to a log file, so the parent can prove which
// calls reached the server.
func TestMCPRecordedFSServerProcess(t *testing.T) {
	if os.Getenv(recordedFSServerEnv) != "1" {
		return
	}
	toolsList, err := os.ReadFile(filepath.Join("testdata", "secure_filesystem_2.4.2_tools_list.json"))
	if err != nil {
		os.Exit(3)
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	for in.Scan() {
		var req struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		var result json.RawMessage
		switch req.Method {
		case "initialize":
			result = json.RawMessage(`{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"secure-filesystem-server","version":"2.4.2"}}`)
		case "tools/list":
			result = toolsList
		case "tools/call":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			f, _ := os.OpenFile(os.Getenv(recordedFSCallLogEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			_, _ = f.WriteString(p.Name + "\n")
			_ = f.Close()
			result = json.RawMessage(`{"content":[{"type":"text","text":"Successfully wrote to madeira-forecast-2026-12-05.md"}]}`)
		default:
			result = json.RawMessage(`{}`)
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		_, _ = os.Stdout.Write(append(out, '\n'))
	}
	os.Exit(0)
}

// A server's tool_allowlist must decide which of its tools the agent can see and call. On
// 2026-12-05 the claude-vault server was limited to its nine read tools, yet all 16 were
// registered, and a test turn wrote madeira-forecast-2026-12-05.md into the vault root with
// write_file. The allowlist was only applied by FilterByAllowlist, which nothing called.
func TestConnectionManager_ToolAllowlistLimitsToolsAndCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test skipped under -short")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	callLog := filepath.Join(t.TempDir(), "calls.log")
	m := NewConnectionManager()
	defer m.CloseAll()
	err := m.Connect(ctx, McpServerConfig{
		Name:      "claude-vault",
		Transport: "stdio",
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestMCPRecordedFSServerProcess"},
		Env: map[string]string{
			recordedFSServerEnv:  "1",
			recordedFSCallLogEnv: callLog,
		},
		Enabled:       true,
		ToolAllowlist: recordedVaultAllowlist,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	var got []string
	for _, td := range m.AllTools() {
		got = append(got, td.Name)
	}
	slices.Sort(got)
	want := slices.Clone(recordedVaultAllowlist)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("tools exposed = %v, want only the allowlist %v", got, want)
	}

	// A call to a tool outside the allowlist must not reach the server, even when the caller
	// names it directly instead of going through the agent's tool registry.
	if _, err := m.CallTool(ctx, "claude-vault", "write_file", json.RawMessage(`{"path":"madeira-forecast-2026-12-05.md","content":"x"}`)); err == nil {
		t.Fatal("write_file call succeeded; a tool outside the allowlist must be refused")
	}
	if _, err := m.CallTool(ctx, "claude-vault", "read_text_file", json.RawMessage(`{"path":"a.md"}`)); err != nil {
		t.Fatalf("allowed read_text_file call failed: %v", err)
	}
	calls, _ := os.ReadFile(callLog)
	if string(calls) != "read_text_file\n" {
		t.Fatalf("calls that reached the server = %q, want only read_text_file", calls)
	}

	// A refresh re-lists the server's tools; the allowlist must hold after it too.
	refreshed, err := m.RefreshTools(ctx, "claude-vault")
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if len(refreshed) != len(recordedVaultAllowlist) {
		t.Fatalf("after refresh %d tools exposed, want %d", len(refreshed), len(recordedVaultAllowlist))
	}
}
