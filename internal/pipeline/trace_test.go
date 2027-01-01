package pipeline

import (
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/session"
)

func TestAnnotateSelectedToolSurfaceForRCA_OverridesSyntheticRoutingToolCount(t *testing.T) {
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("inference")
	tr.Annotate(trace.TraceNSInference+".routing.request_tool_count", 0)

	sess := session.New("s1", "agent1", "Bot")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "ghola"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
	})

	annotateSelectedToolSurfaceForRCA(tr, sess)
	tr.Annotate(trace.TraceNSInference+".routing.request_tool_count", 0)
	annotateSelectedToolSurfaceForRCA(tr, sess)
	pt := tr.Finish("turn-1", "api")
	if len(pt.Stages) != 1 {
		t.Fatalf("stages = %d, want 1", len(pt.Stages))
	}
	meta := pt.Stages[0].Metadata
	if got := meta[trace.TraceNSInference+".routing.request_tool_count"]; got != 2 {
		t.Fatalf("request_tool_count = %#v, want 2", got)
	}
	if got := meta[trace.TraceNSInference+".routing.selected_tool_count"]; got != 2 {
		t.Fatalf("selected_tool_count = %#v, want 2", got)
	}
	if got := meta[trace.TraceNSInference+".routing.tool_count_source"]; got != "session.selected_tool_defs" {
		t.Fatalf("tool_count_source = %#v", got)
	}
	names, ok := meta[trace.TraceNSInference+".routing.selected_tools"].([]string)
	if !ok {
		t.Fatalf("selected_tools = %#v, want []string", meta[trace.TraceNSInference+".routing.selected_tools"])
	}
	if len(names) != 2 || names[0] != "ghola" || names[1] != "get_runtime_context" {
		t.Fatalf("selected_tools = %#v", names)
	}
}
