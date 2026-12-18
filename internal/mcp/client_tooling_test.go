// Code organization: test file split by responsibility (~500-line cap).
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

// --- Connection.listTools tests ---

func TestConnection_ListTools_Success(t *testing.T) {
	expectedID := int64(0)

	toolsResult := map[string]any{
		"tools": []map[string]any{
			{
				"name":        "read_file",
				"description": "Read a file",
				"inputSchema": map[string]any{"type": "object"},
			},
			{
				"name":        "write_file",
				"description": "Write a file",
				"inputSchema": map[string]any{"type": "object"},
			},
		},
	}
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, toolsResult),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.listTools(context.Background())
	if err != nil {
		t.Fatalf("listTools: %v", err)
	}

	if len(conn.Tools) != 2 {
		t.Fatalf("tool count = %d, want 2", len(conn.Tools))
	}
	if conn.Tools[0].Name != "read_file" {
		t.Errorf("tool[0].Name = %s", conn.Tools[0].Name)
	}
	if conn.Tools[1].Name != "write_file" {
		t.Errorf("tool[1].Name = %s", conn.Tools[1].Name)
	}
}

func TestConnection_ListTools_Empty(t *testing.T) {
	expectedID := int64(0)

	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, map[string]any{"tools": []any{}}),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.listTools(context.Background())
	if err != nil {
		t.Fatalf("listTools: %v", err)
	}
	if len(conn.Tools) != 0 {
		t.Errorf("tool count = %d, want 0", len(conn.Tools))
	}
}

func TestConnection_ListTools_Error(t *testing.T) {
	expectedID := int64(0)
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeErrorResponse(expectedID, -32000, "internal error"),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.listTools(context.Background())
	if err == nil {
		t.Fatal("expected listTools error")
	}
}

func TestConnection_ListTools_BadJSON(t *testing.T) {
	expectedID := int64(0)
	// Return a result that is valid JSON-RPC but unparseable tools list.
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, "not an object"),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.listTools(context.Background())
	if err == nil {
		t.Fatal("expected unmarshal error from bad tools result")
	}
}

// --- Connection.CallTool tests ---

func TestConnection_CallTool_Success(t *testing.T) {
	expectedID := int64(0)

	toolResult := map[string]any{
		"content": []map[string]string{
			{"type": "text", "text": "file contents here"},
		},
		"isError": false,
	}
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, toolResult),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	result, err := conn.CallTool(context.Background(), "read_file", json.RawMessage(`{"path":"test.txt"}`))
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	if result.Content != "file contents here" {
		t.Errorf("content = %q", result.Content)
	}
	if result.IsError {
		t.Error("should not be error")
	}

	// Verify the sent request includes the tool name and arguments.
	if len(mt.sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(mt.sent))
	}
	var sentReq map[string]any
	_ = json.Unmarshal(mt.sent[0], &sentReq)
	params := sentReq["params"].(map[string]any)
	if params["name"] != "read_file" {
		t.Errorf("sent tool name = %v", params["name"])
	}
}

func TestConnection_CallTool_IsError(t *testing.T) {
	expectedID := int64(0)

	toolResult := map[string]any{
		"content": []map[string]string{
			{"type": "text", "text": "tool error: file not found"},
		},
		"isError": true,
	}
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, toolResult),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	result, err := conn.CallTool(context.Background(), "read_file", json.RawMessage(`{"path":"missing.txt"}`))
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !result.IsError {
		t.Error("should be error")
	}
	if result.Content != "tool error: file not found" {
		t.Errorf("content = %q", result.Content)
	}
}

func TestConnection_CallTool_RPCError(t *testing.T) {
	expectedID := int64(0)
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeErrorResponse(expectedID, -32000, "server error"),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	_, err := conn.CallTool(context.Background(), "bad_tool", nil)
	if err == nil {
		t.Fatal("expected error from RPC")
	}
}

func TestConnection_CallTool_NonStandardResult(t *testing.T) {
	// When the result doesn't match the expected content structure,
	// CallTool returns the raw result as content string.
	expectedID := int64(0)
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, "plain string result"),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	result, err := conn.CallTool(context.Background(), "custom_tool", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	// Should fall back to raw result string.
	if result.Content == "" {
		t.Error("expected non-empty content from fallback")
	}
}

func TestConnection_CallTool_MultipleContentBlocks(t *testing.T) {
	expectedID := int64(0)

	toolResult := map[string]any{
		"content": []map[string]string{
			{"type": "text", "text": "part1"},
			{"type": "image", "text": "ignored"},
			{"type": "text", "text": "part2"},
		},
		"isError": false,
	}
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, toolResult),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	result, err := conn.CallTool(context.Background(), "multi_tool", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	// KOP-315: image blocks are kept as a reference note rather than silently dropped.
	want := "part1\n[image content: mime=application/octet-stream bytes=0]\npart2"
	if result.Content != want {
		t.Errorf("content = %q, want %q", result.Content, want)
	}
}

// --- Connection.Close tests ---

func TestConnection_Close_WithTransport(t *testing.T) {
	mt := &mockTransport{}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.Close()
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !mt.closed {
		t.Error("transport should be closed")
	}
}

func TestConnection_Close_NilTransport(t *testing.T) {
	conn := &Connection{Name: "test"}
	err := conn.Close()
	if err != nil {
		t.Fatalf("Close with nil transport: %v", err)
	}
}

func TestConnection_Close_TransportError(t *testing.T) {
	mt := &mockTransport{closeErr: fmt.Errorf("close error")}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.Close()
	if err == nil {
		t.Fatal("expected close error")
	}
}

// --- Atomic ID counter tests ---

func TestNextID_Increments(t *testing.T) {
	before := nextID.Load()
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(before+1, "ok"),
		},
	}
	conn := &Connection{Name: "test", transport: mt}
	_, _ = conn.call(context.Background(), "test", nil)

	after := nextID.Load()
	if after != before+1 {
		t.Errorf("nextID went from %d to %d, expected increment by 1", before, after)
	}
}
