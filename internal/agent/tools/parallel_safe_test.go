package tools

import "testing"

// Read-only, stateless tools opt in to parallel execution. Write tools must not: two parallel
// writes could race on shared state, so the default stays sequential.
func TestIsParallelSafe_ReadToolsOptIn(t *testing.T) {
	safe := []Tool{
		&EmailInboxTool{}, &ListMailFoldersTool{}, &ChannelHealthTool{},
		&SlackListChannelsTool{}, &SlackListUsersTool{}, &SlackReadChannelTool{},
		&SlackReadThreadTool{}, &SlackSearchMessagesTool{},
	}
	for _, tool := range safe {
		if !IsParallelSafe(tool) {
			t.Errorf("%T must be parallel-safe", tool)
		}
	}
}

func TestIsParallelSafe_WriteToolsStaySequential(t *testing.T) {
	if IsParallelSafe(&SlackPostMessageTool{}) {
		t.Error("slack write tool must not be parallel-safe")
	}
}

// An MCP server is trusted for parallel calls only when its config says so.
func TestMcpBridgeTool_ParallelSafeFollowsServerSetting(t *testing.T) {
	if IsParallelSafe(&McpBridgeTool{}) {
		t.Error("MCP tool must default to sequential")
	}
	if !IsParallelSafe(&McpBridgeTool{parallelSafe: true}) {
		t.Error("MCP tool must be parallel-safe when its server opts in")
	}
}
