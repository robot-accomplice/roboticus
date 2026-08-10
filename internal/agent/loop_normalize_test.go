// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestLoop_NormalizesMalformedStructuredToolArgumentsBeforeExecution(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "query_table",
			Arguments: `{"table": "sessions, "filters": {}{"table": "sessions", "filters": {}}`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "done"},
		},
	}
	recorder := &recordingToolCallRecorder{}
	obs := &recordingObserver{}
	reg := NewToolRegistry()
	tool := &structuredArgsTool{}
	reg.Register(tool)

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:         mock,
		Tools:       reg,
		Recorder:    recorder,
		Context:     NewContextBuilder(DefaultContextConfig()),
		Normalizers: agenttools.NewNormalizationFactory(),
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("query the sessions table")

	ctx := llm.WithInferenceObserver(context.Background(), obs)
	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "done" {
		t.Fatalf("result = %q, want done", result)
	}
	if tool.calls != 1 {
		t.Fatalf("tool calls = %d, want 1", tool.calls)
	}
	if tool.lastArgs != `{"table": "sessions", "filters": {}}` {
		t.Fatalf("normalized args = %q", tool.lastArgs)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_normalized" {
			found = true
			if got := ev.details["transformer"]; got != "embedded_json_object" {
				t.Fatalf("transformer = %v, want embedded_json_object", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_normalized event")
	}
	if len(recorder.records) == 0 || recorder.records[0].Status != "success" {
		t.Fatalf("expected persisted success record, got %+v", recorder.records)
	}
}

func TestLoop_RejectsMalformedToolArgumentsWithoutQualifiedTransformer(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "query_table",
			Arguments: `table=sessions limit=10`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "done"},
		},
	}
	recorder := &recordingToolCallRecorder{}
	obs := &recordingObserver{}
	reg := NewToolRegistry()
	tool := &structuredArgsTool{}
	reg.Register(tool)

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:         mock,
		Tools:       reg,
		Recorder:    recorder,
		Context:     NewContextBuilder(DefaultContextConfig()),
		Normalizers: agenttools.NewNormalizationFactory(),
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("query the sessions table")

	ctx := llm.WithInferenceObserver(context.Background(), obs)
	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "done" {
		t.Fatalf("result = %q, want done", result)
	}
	if tool.calls != 0 {
		t.Fatalf("tool should not have executed, calls=%d", tool.calls)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_normalization_failed" {
			found = true
			if got := ev.details["disposition"]; got != string(agenttools.NormalizationNoQualifiedTransformer) {
				t.Fatalf("disposition = %v", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_normalization_failed event")
	}
	if len(recorder.records) == 0 || recorder.records[0].Status != "invalid_arguments" {
		t.Fatalf("expected invalid_arguments record, got %+v", recorder.records)
	}
}

func TestLoop_RejectsToolCallOutsideSelectedToolSurface(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-bash",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "bash",
						Arguments: `{"command":"cat requirements.txt"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{DraftJudge: answersEverything(),
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	})
	session.AddUserMessage("read the source file and write outputs")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-out-of-surface"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if bash.calls != 0 {
		t.Fatalf("bash tool executed %d times, want 0", bash.calls)
	}
	if len(recorder.records) == 0 || recorder.records[0].Status != "out_of_surface" {
		t.Fatalf("expected out_of_surface record, got %+v", recorder.records)
	}
	// The rejection must enumerate the on-surface tools so a weaker model can
	// pivot to an available equivalent instead of dead-ending (manual exercise
	// 2026-06-10: deepseek reached for bash, got a bare rejection, gave up).
	out := recorder.records[0].Output
	for _, want := range []string{"read_file", "write_file"} {
		if !strings.Contains(out, want) {
			t.Fatalf("out-of-surface rejection should list available tool %q; got %q", want, out)
		}
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_blocked" {
			found = true
			if got := ev.details["reason_code"]; got != "tool_not_selected" {
				t.Fatalf("reason_code = %v, want tool_not_selected", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_blocked event")
	}
}

func TestLoop_NormalizesSelectedToolAliasBeforeSurfaceCheck(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-web",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "web_fetch",
						Arguments: `{"url":"https://example.com"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Fetched."},
		},
	}
	reg := NewToolRegistry()
	fetch := &namedTestTool{name: "http_fetch"}
	reg.Register(fetch)
	recorder := &recordingToolCallRecorder{}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-web-alias", "agent-1", "TestBot")
	session.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	})
	session.AddUserMessage("fetch the source and write an artifact")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-web-alias"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Fetched." {
		t.Fatalf("result = %q, want Fetched.", result)
	}
	if fetch.calls != 1 {
		t.Fatalf("http_fetch calls = %d, want 1", fetch.calls)
	}
	if len(recorder.records) == 0 {
		t.Fatal("expected recorded tool execution")
	}
	if got := recorder.records[0].ToolName; got != "http_fetch" {
		t.Fatalf("recorded tool = %q, want http_fetch", got)
	}
	for _, rec := range recorder.records {
		if rec.Status == "out_of_surface" {
			t.Fatalf("alias should not be rejected out of surface: %+v", rec)
		}
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_name_alias_normalized" {
			found = true
			if got := ev.details["requested"]; got != "web_fetch" {
				t.Fatalf("requested = %v, want web_fetch", got)
			}
			if got := ev.details["canonical"]; got != "http_fetch" {
				t.Fatalf("canonical = %v, want http_fetch", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_name_alias_normalized event")
	}
}

func TestLoop_NormalizesTargetlessBrowserSourceReadToFetchForExpectedURL(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "phi4-mini:latest",
				Provider: "ollama",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-browser-snapshot",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "browser_snapshot",
						Arguments: `{}`,
					},
				}},
			},
			{Model: "phi4-mini:latest", Provider: "ollama", Content: "The runtime fetched https://example.com."},
		},
	}
	reg := NewToolRegistry()
	fetch := &namedTestTool{name: "http_fetch"}
	reg.Register(fetch)
	recorder := &recordingToolCallRecorder{}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-targetless-browser-source-read", "agent-1", "TestBot")
	session.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_snapshot"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
	})
	session.SetExpectedSourceURLs([]string{"https://example.com"})
	session.AddUserMessage("Use browser or web tools to inspect https://example.com.")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-targetless-browser-source-read"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "The runtime fetched https://example.com." {
		t.Fatalf("result = %q", result)
	}
	if fetch.calls != 1 {
		t.Fatalf("http_fetch calls = %d, want 1", fetch.calls)
	}
	if !strings.Contains(fetch.lastArgs, `"url":"https://example.com"`) {
		t.Fatalf("fetch args = %q, want expected source URL", fetch.lastArgs)
	}
	if len(recorder.records) == 0 {
		t.Fatal("expected recorded tool execution")
	}
	if got := recorder.records[0].ToolName; got != "http_fetch" {
		t.Fatalf("recorded tool = %q, want http_fetch", got)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_source_read_tool_normalized" {
			found = true
			if got := ev.details["requested"]; got != "browser_snapshot" {
				t.Fatalf("requested = %v, want browser_snapshot", got)
			}
			if got := ev.details["canonical"]; got != "http_fetch" {
				t.Fatalf("canonical = %v, want http_fetch", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_source_read_tool_normalized event")
	}
}

func TestLoop_NormalizesAllowedTildePathBeforePolicy(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("UserHomeDir() failed: %v", err)
	}
	root, err := os.MkdirTemp(home, ".roboticus-loop-tilde-*")
	if err != nil {
		t.Fatalf("create home temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(root) }()
	if err := os.WriteFile(filepath.Join(root, "ARCHITECTURE.md"), []byte("architecture"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	tildePath := "~/" + filepath.Base(root) + "/ARCHITECTURE.md"

	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-read",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "read_file",
						Arguments: `{"path":` + quoteJSONString(t, tildePath) + `}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&agenttools.ReadFileTool{})
	recorder := &recordingToolCallRecorder{}
	cfg := policy.DefaultConfig()
	cfg.WorkspaceOnly = true
	cfg.AllowedPaths = []string{root}
	deps := LoopDeps{DraftJudge: answersEverything(),
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Policy:   policy.NewEngine(cfg),
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-tilde", "agent-1", "TestBot")
	session.Workspace = t.TempDir()
	session.AllowedPaths = []string{root}
	session.Authority = core.AuthorityOperator
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}}})
	session.AddUserMessage("read the architecture document")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-tilde"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if len(recorder.records) == 0 {
		t.Fatal("expected tool execution record")
	}
	first := recorder.records[0]
	if first.Status != "success" {
		t.Fatalf("tool status = %q output=%q", first.Status, first.Output)
	}
	if strings.Contains(first.Input, "~") {
		t.Fatalf("policy/execution input still contains tilde: %q", first.Input)
	}
	var input struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(first.Input), &input); err != nil {
		t.Fatalf("unmarshal tool input %q: %v", first.Input, err)
	}
	if input.Path != filepath.Join(root, "ARCHITECTURE.md") {
		t.Fatalf("tool path = %q, want canonical path under %q", input.Path, root)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_path_alias_normalized" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected path alias normalization event")
	}
}
