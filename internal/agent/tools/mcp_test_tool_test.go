package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

type stubMcpTester struct {
	results map[string][]mcp.ToolDescriptor
	errs    map[string]error
}

func (s *stubMcpTester) RefreshTools(_ context.Context, name string) ([]mcp.ToolDescriptor, error) {
	if err, ok := s.errs[name]; ok {
		return nil, err
	}
	return s.results[name], nil
}

func TestMcpTestTool_ProbesServersAndMarksRemoteErrors(t *testing.T) {
	servers := []core.MCPServerEntry{
		{Name: "linear", Enabled: true},
		{Name: "github", Enabled: true},
		{Name: "disabled_srv", Enabled: false},
	}
	tester := &stubMcpTester{
		results: map[string][]mcp.ToolDescriptor{
			"linear": {{Name: "list_issues"}, {Name: "create_issue"}},
		},
		errs: map[string]error{
			"github": errors.New("connection refused"),
		},
	}
	tool := NewMcpTestTool(servers, tester)

	// Single healthy server -> OK and OutsideAuthor=false.
	okRes, err := tool.Execute(context.Background(), `{"server_name":"linear"}`, &Context{})
	if err != nil {
		t.Fatalf("mcp_test linear: %v", err)
	}
	if okRes.OutsideAuthor {
		t.Fatal("healthy probe with no remote error must not set OutsideAuthor")
	}
	if !strings.Contains(okRes.Output, "linear: OK") || !strings.Contains(okRes.Output, "2 tools") {
		t.Fatalf("unexpected linear output:\n%s", okRes.Output)
	}

	// All enabled servers -> includes failing server and marks OutsideAuthor=true.
	allRes, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("mcp_test all: %v", err)
	}
	if !allRes.OutsideAuthor {
		t.Fatal("probe quoting remote error must set OutsideAuthor=true")
	}
	if !strings.Contains(allRes.Output, "github: FAIL") || !strings.Contains(allRes.Output, "connection refused") {
		t.Fatalf("unexpected all output:\n%s", allRes.Output)
	}
	if strings.Contains(allRes.Output, "disabled_srv") {
		t.Fatalf("disabled server should be skipped when no server_name is specified:\n%s", allRes.Output)
	}
}
