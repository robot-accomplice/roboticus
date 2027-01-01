package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestBuildRequest_StubbedToolResultsWarnAgainstConfabulation(t *testing.T) {
	// Tight budget that forces older current-turn tool results to be stubbed.
	tightCfg := DefaultContextConfig()
	tightCfg.MaxTokens = 1600
	tightCfg.ModelContextWindow = 2048
	tightCB := NewContextBuilder(tightCfg)
	tightCB.SetSystemPrompt("You are a helpful assistant.")

	sess := NewSession("sess-evict-443", "agent-1", "Test")
	sess.AddUserMessage("Review the repository files.")
	bigFile := strings.Repeat("func example() { return }\n", 180)
	for i, name := range []string{"go.mod", "main.go", "daemon.go", "pipeline.go"} {
		callID := "call-" + name
		sess.AddAssistantMessage("", []llm.ToolCall{{
			ID:       callID,
			Type:     "function",
			Function: llm.ToolCallFunc{Name: "read_file", Arguments: `{"path":"` + name + `"}`},
		}})
		sess.AddToolResult(callID, "read_file", "// file "+name+" ("+string(rune('0'+i))+")\n"+bigFile, false)
	}

	req := tightCB.BuildRequest(sess)
	foundStubWarning := false
	for _, m := range req.Messages {
		if m.Role == "tool" && strings.Contains(m.Content, "Do not guess, reconstruct, or cite details from this removed output") {
			foundStubWarning = true
		}
	}
	if !foundStubWarning {
		t.Fatalf("expected stubbed tool result to carry anti-confabulation instruction")
	}

	// Ample budget on a fresh session: all tool results fit verbatim -> no stub warning.
	ampleCfg := DefaultContextConfig()
	ampleCfg.MaxTokens = 32000
	ampleCfg.ModelContextWindow = 65536
	ampleCB := NewContextBuilder(ampleCfg)
	ampleCB.SetSystemPrompt("You are a helpful assistant.")

	freshSess := NewSession("sess-ample-443", "agent-1", "Test")
	freshSess.AddUserMessage("Review the repository files.")
	for i, name := range []string{"go.mod", "main.go", "daemon.go", "pipeline.go"} {
		callID := "call-" + name
		freshSess.AddAssistantMessage("", []llm.ToolCall{{
			ID:       callID,
			Type:     "function",
			Function: llm.ToolCallFunc{Name: "read_file", Arguments: `{"path":"` + name + `"}`},
		}})
		freshSess.AddToolResult(callID, "read_file", "// file "+name+" ("+string(rune('0'+i))+")\n"+bigFile, false)
	}

	ampleReq := ampleCB.BuildRequest(freshSess)
	for _, m := range ampleReq.Messages {
		if strings.Contains(m.Content, "Do not guess, reconstruct, or cite details from this removed output") {
			t.Fatalf("did not expect stub warning when no tool results were evicted: %q", m.Content)
		}
	}
}
