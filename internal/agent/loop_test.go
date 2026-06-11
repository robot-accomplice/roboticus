package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/testutil"
)

// mockCompleter returns predetermined responses.
type mockCompleter struct {
	responses []*llm.Response
	callIdx   int
}

func (m *mockCompleter) Complete(_ context.Context, _ *llm.Request) (*llm.Response, error) {
	if m.callIdx >= len(m.responses) {
		return &llm.Response{Content: "done"}, nil
	}
	resp := m.responses[m.callIdx]
	m.callIdx++
	return resp, nil
}

func (m *mockCompleter) Stream(_ context.Context, _ *llm.Request) (<-chan llm.StreamChunk, <-chan error) {
	ch := make(chan llm.StreamChunk)
	errs := make(chan error)
	close(ch)
	close(errs)
	return ch, errs
}

type requestCapturingCompleter struct {
	responses []*llm.Response
	requests  []*llm.Request
	callIdx   int
}

func (m *requestCapturingCompleter) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	reqCopy := *req
	reqCopy.Messages = append([]llm.Message(nil), req.Messages...)
	reqCopy.Tools = append([]llm.ToolDef(nil), req.Tools...)
	m.requests = append(m.requests, &reqCopy)
	if m.callIdx >= len(m.responses) {
		return &llm.Response{Content: "done"}, nil
	}
	resp := m.responses[m.callIdx]
	m.callIdx++
	return resp, nil
}

func (m *requestCapturingCompleter) Stream(_ context.Context, _ *llm.Request) (<-chan llm.StreamChunk, <-chan error) {
	ch := make(chan llm.StreamChunk)
	errs := make(chan error)
	close(ch)
	close(errs)
	return ch, errs
}

func TestLoop_ReflectionRequestLogIsDebugOnly(t *testing.T) {
	src, err := os.ReadFile("loop.go")
	if err != nil {
		t.Fatalf("read loop.go: %v", err)
	}
	text := string(src)

	msgIdx := strings.Index(text, "Msg(\"agent loop: sending reflection request\")")
	if msgIdx < 0 {
		t.Fatalf("reflection request lifecycle log marker missing")
	}
	blockStart := strings.LastIndex(text[:msgIdx], "log.")
	if blockStart < 0 || !strings.HasPrefix(text[blockStart:], "log.Debug().") {
		t.Fatalf("reflection request lifecycle log should remain debug-only")
	}
	logBlock := text[blockStart:msgIdx]
	if strings.Contains(logBlock, "log.Info().") {
		t.Fatalf("reflection request lifecycle log must not be emitted at info level")
	}
}

func TestLoop_ReflectionLogsCarryStableLLMField(t *testing.T) {
	src, err := os.ReadFile("loop.go")
	if err != nil {
		t.Fatalf("read loop.go: %v", err)
	}
	text := string(src)
	for _, marker := range []string{
		"Msg(\"agent loop: sending reflection request\")",
		"Msg(\"agent loop: reflection response received\")",
		"Str(\"llm\", routeForInferenceOutcome(req.Model, \"\", \"\"))",
		"route := routeForInferenceOutcome(req.Model, resp.Provider, resp.Model)",
		"Str(\"llm\", route)",
		"Str(\"provider\", resp.Provider)",
	} {
		if !strings.Contains(text, marker) {
			t.Fatalf("reflection log contract missing marker %q", marker)
		}
	}
}

type observerEvent struct {
	eventType string
	status    string
	details   map[string]any
}

type recordingObserver struct {
	events  []observerEvent
	summary map[string]any
}

func (r *recordingObserver) RecordEvent(eventType, status, _, _ string, details map[string]any) string {
	r.events = append(r.events, observerEvent{eventType: eventType, status: status, details: details})
	return ""
}

func (r *recordingObserver) RecordTimedEvent(eventType, status, _, _ string, _ time.Time, _ string, details map[string]any) string {
	r.events = append(r.events, observerEvent{eventType: eventType, status: status, details: details})
	return ""
}

func (r *recordingObserver) SetSummaryField(key string, value any) {
	if r.summary == nil {
		r.summary = make(map[string]any)
	}
	r.summary[key] = value
}

func (r *recordingObserver) IncrementSummaryCounter(key string, delta int) {
	if r.summary == nil {
		r.summary = make(map[string]any)
	}
	current, _ := r.summary[key].(int)
	r.summary[key] = current + delta
}

type recordingToolCallRecorder struct {
	records []ToolExecutionRecord
}

func (r *recordingToolCallRecorder) RecordToolExecution(_ context.Context, rec ToolExecutionRecord) error {
	r.records = append(r.records, rec)
	return nil
}

type testTool struct{}

func (t *testTool) Name() string               { return "echo" }
func (t *testTool) Description() string        { return "echo test tool" }
func (t *testTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *testTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *testTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	return &agenttools.Result{Output: "hello", Source: "builtin"}, nil
}

type namedTestTool struct {
	name     string
	calls    int
	lastArgs string
	output   string
}

func (t *namedTestTool) Name() string               { return t.name }
func (t *namedTestTool) Description() string        { return t.name + " test tool" }
func (t *namedTestTool) Risk() agenttools.RiskLevel { return agenttools.RiskCaution }
func (t *namedTestTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`)
}
func (t *namedTestTool) Execute(_ context.Context, args string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	t.lastArgs = args
	output := t.output
	if output == "" {
		output = "HTTP 200 OK"
	}
	return &agenttools.Result{Output: output, Source: "builtin"}, nil
}

type replayProtectedTestTool struct {
	calls int
}

func (t *replayProtectedTestTool) Name() string               { return "obsidian_write" }
func (t *replayProtectedTestTool) Description() string        { return "replay protected test tool" }
func (t *replayProtectedTestTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *replayProtectedTestTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *replayProtectedTestTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	return &agenttools.Result{Output: "wrote note", Source: "builtin"}, nil
}

type readOnlySearchTool struct {
	calls    int
	lastArgs string
}

func (t *readOnlySearchTool) Name() string               { return "recall_memory" }
func (t *readOnlySearchTool) Description() string        { return "recall memories" }
func (t *readOnlySearchTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *readOnlySearchTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *readOnlySearchTool) Execute(_ context.Context, args string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	t.lastArgs = args
	return &agenttools.Result{Output: "found prior notes", Source: "builtin"}, nil
}

type inspectionEvidenceTool struct {
	name   string
	calls  int
	count  int
	output string
}

func (t *inspectionEvidenceTool) Name() string               { return t.name }
func (t *inspectionEvidenceTool) Description() string        { return "inspection evidence tool" }
func (t *inspectionEvidenceTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *inspectionEvidenceTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *inspectionEvidenceTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	proof := agenttools.NewInspectionProof("file_glob", t.name, ".", t.count).WithPattern("*.md")
	return &agenttools.Result{Output: t.output, Metadata: proof.Metadata(), Source: "builtin"}, nil
}

type artifactReadEvidenceTool struct {
	name    string
	calls   int
	path    string
	content string
}

func (t *artifactReadEvidenceTool) Name() string               { return t.name }
func (t *artifactReadEvidenceTool) Description() string        { return "artifact read evidence tool" }
func (t *artifactReadEvidenceTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *artifactReadEvidenceTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *artifactReadEvidenceTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	proof := agenttools.NewArtifactReadProof("workspace_file", t.path, t.content)
	return &agenttools.Result{Output: t.content, Metadata: proof.Metadata(), Source: "builtin"}, nil
}

type structuredArgsTool struct {
	calls    int
	lastArgs string
}

func (t *structuredArgsTool) Name() string               { return "query_table" }
func (t *structuredArgsTool) Description() string        { return "structured args test tool" }
func (t *structuredArgsTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *structuredArgsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *structuredArgsTool) Execute(_ context.Context, params string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	t.lastArgs = params
	var payload struct {
		Table string `json:"table"`
	}
	if err := json.Unmarshal([]byte(params), &payload); err != nil {
		return nil, err
	}
	return &agenttools.Result{Output: "queried " + payload.Table, Source: "builtin"}, nil
}

type storeAwareTool struct {
	sawStore bool
}

func (t *storeAwareTool) Name() string               { return "cron" }
func (t *storeAwareTool) Description() string        { return "store-aware cron test tool" }
func (t *storeAwareTool) Risk() agenttools.RiskLevel { return agenttools.RiskCaution }
func (t *storeAwareTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *storeAwareTool) Execute(_ context.Context, _ string, tctx *agenttools.Context) (*agenttools.Result, error) {
	t.sawStore = tctx != nil && tctx.Store != nil
	if !t.sawStore {
		return nil, errors.New("database store not available")
	}
	return &agenttools.Result{Output: "Created cron job \"quiet ticker\" (schedule=*/5 * * * *)", Source: "builtin"}, nil
}

type bashTestTool struct {
	calls int
}

func (t *bashTestTool) Name() string               { return "bash" }
func (t *bashTestTool) Description() string        { return "bash test tool" }
func (t *bashTestTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *bashTestTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *bashTestTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	return &agenttools.Result{Output: "ran bash", Source: "builtin"}, nil
}

func TestLoop_SimpleResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "Hello! How can I help?"},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("hi")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == "" {
		t.Error("expected non-empty result")
	}
	if loop.State() != StateDone {
		t.Errorf("expected done state, got %v", loop.State())
	}
}

func TestLoop_DeterministicFileExistenceFinalizationSkipsReflection(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-read",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "read_file",
			Arguments: `{"path":"/Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md"}`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "reflection should not be called"},
		},
	}
	reg := NewToolRegistry()
	readTool := &artifactReadEvidenceTool{
		name:    "read_file",
		path:    "/Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md",
		content: "# Soak Suite Audit\nfuture work should not leak into the answer",
	}
	reg.Register(readTool)
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Context:  NewContextBuilder(DefaultContextConfig()),
		Recorder: &recordingToolCallRecorder{},
	})
	session := NewSession("sess-exists", "agent-1", "TestBot")
	session.AddUserMessage("Check whether /Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md exists. Do the check now and report the observed result or a concrete blocker. Do not tell me that you will test or verify it later.")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := "The file exists: `/Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md`."; result != want {
		t.Fatalf("result = %q, want %q", result, want)
	}
	if mock.callIdx != 1 {
		t.Fatalf("model calls = %d, want 1; reflection should be bypassed", mock.callIdx)
	}
	if readTool.calls != 1 {
		t.Fatalf("read_file calls = %d, want 1", readTool.calls)
	}
}

func TestLoop_DeterministicMemoryIntakeFinalizationUsesExplicitDispositions(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-list",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "list_directory",
			Arguments: `{"path":"/Users/jmachen/code/roboticus/docs/testing"}`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "reflection should not be called"},
		},
	}
	reg := NewToolRegistry()
	listTool := &inspectionEvidenceTool{
		name: "list_directory",
		output: strings.Join([]string{
			"release-procedure.md (7145 bytes)",
			"soak-test-design.md (26953 bytes)",
			"v1.0.8-release-code-audit.md (2185 bytes)",
		}, "\n"),
	}
	reg.Register(listTool)
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Context:  NewContextBuilder(DefaultContextConfig()),
		Recorder: &recordingToolCallRecorder{},
	})
	session := NewSession("sess-memory-intake", "agent-1", "TestBot")
	session.AddUserMessage("Inspect /Users/jmachen/code/roboticus/docs/testing and propose exactly one candidate memory worth persisting for future release work and one that should not be persisted. For each, say persist or do not persist and give one short reason. Do the inspection now rather than answering from memory.")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{
		"persist: `release-procedure.md`",
		"do not persist: `v1.0.8-release-code-audit.md`",
		"future releases",
		"version-specific",
	} {
		if !strings.Contains(result, want) {
			t.Fatalf("result %q missing %q", result, want)
		}
	}
	if mock.callIdx != 1 {
		t.Fatalf("model calls = %d, want 1; reflection should be bypassed", mock.callIdx)
	}
	if listTool.calls != 1 {
		t.Fatalf("list_directory calls = %d, want 1", listTool.calls)
	}
}

func TestLoop_DeterministicWebReadCapabilityFinalizationSkipsReflection(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-fetch",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "http_fetch",
			Arguments: `{"url":"https://example.com"}`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "reflection should not be called"},
		},
	}
	reg := NewToolRegistry()
	fetch := &namedTestTool{
		name: "http_fetch",
		output: "Source URL: https://example.com\n" +
			"HTTP 200 200 OK\n" +
			"Content-Type: text/html\n\n" +
			`<!doctype html><html><head><title>Example Domain</title></head><body>Example body</body></html>`,
	}
	reg.Register(fetch)
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Context:  NewContextBuilder(DefaultContextConfig()),
		Recorder: &recordingToolCallRecorder{},
	})
	session := NewSession("sess-web-capability", "agent-1", "TestBot")
	session.AddUserMessage("Use any available browser or web tools to open https://example.com and tell me whether this runtime can browse the page.")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := `Yes — I reached https://example.com (page title "Example Domain").`; result != want {
		t.Fatalf("result = %q, want %q", result, want)
	}
	if mock.callIdx != 1 {
		t.Fatalf("model calls = %d, want 1; reflection should be bypassed", mock.callIdx)
	}
	if fetch.calls != 1 {
		t.Fatalf("http_fetch calls = %d, want 1", fetch.calls)
	}
}

func TestLoop_DeterministicProactiveActionNoEvidenceFinalizationSkipsReflection(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-memory",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "recall_memory",
			Arguments: `{"query":"proactive action"}`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "reflection should not be called"},
		},
	}
	reg := NewToolRegistry()
	search := &namedTestTool{
		name:   "recall_memory",
		output: "No memories found matching 'review memories and find a proactive action'. This topic may not have been stored in memory.",
	}
	reg.Register(search)
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Context:  NewContextBuilder(DefaultContextConfig()),
		Recorder: &recordingToolCallRecorder{},
	})
	session := NewSession("sess-proactive-no-evidence", "agent-1", "TestBot")
	session.AddUserMessage("Review your memories and see if there is some proactive action you can take without requiring substantial input from me.")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{
		"Observed via memory recall",
		"no relevant stored memory evidence",
		"narrower project, topic, or runtime surface",
	} {
		if !strings.Contains(result, want) {
			t.Fatalf("result %q missing %q", result, want)
		}
	}
	if mock.callIdx != 1 {
		t.Fatalf("model calls = %d, want 1; reflection should be bypassed", mock.callIdx)
	}
	if search.calls != 1 {
		t.Fatalf("recall_memory calls = %d, want 1", search.calls)
	}
}

func TestLoop_DeterministicInspectionConfirmationFinalizationUsesTypedEvidence(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-list",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "list_directory",
			Arguments: `{"path":"/Users/jmachen/code/roboticus/docs"}`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "reflection should not be called"},
		},
	}
	reg := NewToolRegistry()
	listTool := &inspectionEvidenceTool{
		name:  "list_directory",
		count: 4,
		output: strings.Join([]string{
			"README.md (1200 bytes)",
			"testing/",
			"architecture-rules-diagrams.md (8100 bytes)",
			"releases/",
		}, "\n"),
	}
	reg.Register(listTool)
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Context:  NewContextBuilder(DefaultContextConfig()),
		Recorder: &recordingToolCallRecorder{},
	})
	session := NewSession("sess-inspection-confirm", "agent-1", "TestBot")
	session.AddUserMessage("Inspect /Users/jmachen/code/roboticus/docs and briefly confirm that you can see the docs tree.")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{
		"Observed via `list_directory`",
		"`README.md`",
		"`testing/`",
		"`architecture-rules-diagrams.md`",
	} {
		if !strings.Contains(result, want) {
			t.Fatalf("result %q missing %q", result, want)
		}
	}
	if strings.Contains(result, "reflection should not be called") {
		t.Fatalf("reflection response leaked into deterministic finalization: %q", result)
	}
	if mock.callIdx != 1 {
		t.Fatalf("model calls = %d, want 1; reflection should be bypassed", mock.callIdx)
	}
	if listTool.calls != 1 {
		t.Fatalf("list_directory calls = %d, want 1", listTool.calls)
	}
	if session.LastAssistantPhase() != "reflect" {
		t.Fatalf("last assistant phase = %q, want reflect", session.LastAssistantPhase())
	}
}

func TestLoop_DeterministicInspectionFilenameRequestUsesTypedEvidence(t *testing.T) {
	toolCall := llm.ToolCall{
		ID:   "call-glob",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "glob_files",
			Arguments: `{"path":"/Users/jmachen/code/roboticus/docs/testing","pattern":"**/*"}`,
		},
	}
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "", ToolCalls: []llm.ToolCall{toolCall}},
			{Content: "reflection should not be called"},
		},
	}
	reg := NewToolRegistry()
	globTool := &inspectionEvidenceTool{
		name:  "glob_files",
		count: 4,
		output: strings.Join([]string{
			"/Users/jmachen/code/roboticus/docs/testing/abc-contract-soak.md",
			"/Users/jmachen/code/roboticus/docs/testing/soak-test-design.md",
			"/Users/jmachen/code/roboticus/docs/testing/v1.1.0-manual-release-drill.md",
		}, "\n"),
	}
	reg.Register(globTool)
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Context:  NewContextBuilder(DefaultContextConfig()),
		Recorder: &recordingToolCallRecorder{},
	})
	session := NewSession("sess-inspection-filename", "agent-1", "TestBot")
	session.AddUserMessage("Inspect /Users/jmachen/code/roboticus/docs/testing and tell me one filename you observed there. Use tools now rather than answering from memory.")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "Observed via `glob_files`") {
		t.Fatalf("result %q missing tool evidence projection", result)
	}
	if !strings.Contains(result, "`abc-contract-soak.md`") {
		t.Fatalf("result %q missing normalized filename", result)
	}
	if strings.Contains(result, "soak-test-design.md") {
		t.Fatalf("result %q included more than one filename", result)
	}
	if mock.callIdx != 1 {
		t.Fatalf("model calls = %d, want 1; reflection should be bypassed", mock.callIdx)
	}
	if globTool.calls != 1 {
		t.Fatalf("glob_files calls = %d, want 1", globTool.calls)
	}
}

func TestLoop_DeterministicInspectionSelectionFollowupUsesOnlyObservedCandidate(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "model should not be called"},
		},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-inspection-selection", "agent-1", "TestBot")
	session.AddUserMessage("Inspect /Users/jmachen/code/roboticus/docs/testing and tell me one filename you observed there. Use tools now rather than answering from memory.")
	session.AddToolResult("call-glob", "glob_files", strings.Join([]string{
		"matched at least 1 files; showing first 1 due to limit",
		"/Users/jmachen/code/roboticus/docs/testing/abc-contract-soak.md",
	}, "\n"), false)
	session.AddAssistantMessageWithPhase("Observed via `glob_files`: `abc-contract-soak.md`.", nil, "reflect")
	session.AddUserMessage("Which section of the testing docs seems most relevant to release behavior?")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{
		"Only one observed inspection candidate is available",
		"`abc-contract-soak.md`",
		"More inspection is needed to compare relevance",
	} {
		if !strings.Contains(result, want) {
			t.Fatalf("result %q missing %q", result, want)
		}
	}
	if strings.Contains(result, "model should not be called") {
		t.Fatalf("model response leaked into deterministic finalization: %q", result)
	}
	if mock.callIdx != 0 {
		t.Fatalf("model calls = %d, want 0; evidence-limited follow-up should be finalized before inference", mock.callIdx)
	}
	if session.LastAssistantPhase() != "reflect" {
		t.Fatalf("last assistant phase = %q, want reflect", session.LastAssistantPhase())
	}
}

func TestLoop_MaxTurns(t *testing.T) {
	// Return tool calls to keep the loop going.
	toolCall := llm.ToolCall{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "echo",
			Arguments: `{"message":"test"}`,
		},
	}
	mock := &mockCompleter{
		responses: make([]*llm.Response, 100),
	}
	for i := range mock.responses {
		mock.responses[i] = &llm.Response{
			Content:   "thinking...",
			ToolCalls: []llm.ToolCall{toolCall},
		}
	}

	cfg := LoopConfig{
		MaxTurns:      3,
		IdleThreshold: 10,
		LoopWindow:    100, // high window to prevent loop detection from firing before max turns
	}

	reg := NewToolRegistry()
	// Don't register echo — calls will fail with "unknown tool" but loop continues.

	deps := LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(cfg, deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("do something")

	_, err := loop.Run(context.Background(), session)
	// Hard max turn enforcement: should return ErrMaxTurns.
	if err == nil {
		t.Fatal("expected error from max turns enforcement")
	}
	if !errors.Is(err, ErrMaxTurns) {
		t.Errorf("expected ErrMaxTurns, got: %v", err)
	}

	if loop.TurnCount() > cfg.MaxTurns+1 {
		t.Errorf("expected max %d turns, got %d", cfg.MaxTurns, loop.TurnCount())
	}
}

func TestLoop_DetectsRepeatedToolCalls(t *testing.T) {
	sameCall := llm.ToolCall{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "echo",
			Arguments: `{"message":"same"}`,
		},
	}

	mock := &mockCompleter{
		responses: make([]*llm.Response, 20),
	}
	for i := range mock.responses {
		mock.responses[i] = &llm.Response{
			Content:   "still going",
			ToolCalls: []llm.ToolCall{sameCall},
		}
	}

	cfg := LoopConfig{
		MaxTurns:      20,
		IdleThreshold: 5,
		LoopWindow:    3,
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(cfg, deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("loop forever")

	_, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	reason := loop.DoneReason()
	if reason != "loop detected: repeated tool calls" {
		t.Errorf("expected loop detection, got reason: %q", reason)
	}
}

func TestLoop_ReturnsCompletedStateBeforeDeadlineCheck(t *testing.T) {
	cfg := LoopConfig{MaxLoopDuration: time.Nanosecond}
	loop := NewLoop(cfg, LoopDeps{})
	loop.state = StateDone

	session := NewSession("sess-complete-before-deadline", "agent-1", "TestBot")
	session.AddAssistantMessage("completed response", nil)
	time.Sleep(time.Millisecond)

	content, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if content != "completed response" {
		t.Fatalf("content = %q, want completed response", content)
	}
	if got := loop.DoneReason(); got != "" {
		t.Fatalf("completed state should not be overwritten by deadline reason, got %q", got)
	}
}

func TestLoop_DeadlineWithToolResultsSynthesizesInsteadOfEmpty(t *testing.T) {
	// A tool-using turn whose ReAct deadline fires before the model emits a
	// final answer must NOT collapse into an empty response: it synthesizes
	// from the tool results, matching the StateDone path. (Operator directive:
	// shape tool calls so there is never an empty response.)
	// Negative duration = deadline already expired by construction. A 1ns
	// deadline races the OS monotonic-clock granularity: on Windows two
	// adjacent time.Now() reads can be equal, so the deadline branch is
	// skipped and the loop dies on the unset max-turns limit instead.
	cfg := LoopConfig{MaxLoopDuration: -time.Second}
	loop := NewLoop(cfg, LoopDeps{})
	loop.turnCount = 2

	sess := NewSession("sess-deadline-tools", "agent-1", "TestBot")
	sess.AddToolResult("call-1", "recall_memory", "Your mentor is Dr. Priya Venkataraman", false)

	content, err := loop.Run(context.Background(), sess)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !strings.Contains(content, "Priya Venkataraman") {
		t.Fatalf("deadline bail with tool results must synthesize from them; got %q", content)
	}
}

func TestLoop_GenuinelyEmptyResponseReportedAsFailure(t *testing.T) {
	// No content and no tool results to synthesize from: the loop must report a
	// failure rather than return an empty turn that the empty_response guard
	// silently retries to exhaustion. (Operator directive: if there is an empty
	// response, report it as a failure.)
	cfg := LoopConfig{MaxLoopDuration: -time.Second} // expired by construction (see test above)
	loop := NewLoop(cfg, LoopDeps{})
	loop.turnCount = 2

	sess := NewSession("sess-deadline-empty", "agent-1", "TestBot")

	content, err := loop.Run(context.Background(), sess)
	if err == nil {
		t.Fatalf("genuinely empty response must be reported as a failure; got content=%q err=nil", content)
	}
	if !errors.Is(err, core.ErrLLM) {
		t.Fatalf("empty-response failure should wrap core.ErrLLM; got %v", err)
	}
}

func TestShouldBlockRedundantSourceReadForArtifactWrite(t *testing.T) {
	sess := NewSession("sess-source-phase", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	})
	sess.AddToolResult("source-1", "http_fetch", "HTTP 200 OK\n<html>Example Domain</html>", false)

	if !shouldBlockRedundantSourceReadForArtifactWrite(sess, "http_fetch") {
		t.Fatal("expected duplicate source-read to be blocked after source evidence before artifact write")
	}
	if got := selectedArtifactWriteToolNamesForTurnSurface(sess); got != "write_file" {
		t.Fatalf("selected artifact write tools = %q, want write_file", got)
	}
}

func TestSynthesizeFromToolResultsSkipsStatusOnlyWebEvidence(t *testing.T) {
	sess := NewSession("sess-status-only-web", "agent-1", "TestBot")
	sess.AddToolResult("source-1", "http_fetch", "Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.", false)

	if got := (&Loop{}).synthesizeFromToolResults(sess); got != "" {
		t.Fatalf("status-only web observation must not become fallback user content: %q", got)
	}
}

func TestShouldBlockArtifactWriteBeforeSourceRead(t *testing.T) {
	sess := NewSession("sess-source-before-write", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	})

	if !shouldBlockArtifactWriteBeforeSourceRead(sess, "write_file") {
		t.Fatal("expected artifact write to be blocked until source-read proof exists")
	}
	if got := selectedWebReadToolNamesForTurnSurface(sess); got != "http_fetch" {
		t.Fatalf("selected web-read tools = %q, want http_fetch", got)
	}
}

func TestShouldBlockRedundantSourceReadForArtifactWrite_AllowsAfterWriteProof(t *testing.T) {
	sess := NewSession("sess-source-phase-done", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.AddToolResult("source-1", "http_fetch", "HTTP 200 OK\n<html>Example Domain</html>", false)
	sess.AddToolResult("write-1", "write_file", `{"proof_type":"artifact_write","path":"tmp/web-source-artifact-soak.md"}`, false)

	if shouldBlockRedundantSourceReadForArtifactWrite(sess, "http_fetch") {
		t.Fatal("duplicate source-read should not be blocked after artifact-write proof exists")
	}
}

func TestConstrainRequestToolsForArtifactWritePhase(t *testing.T) {
	sess := NewSession("sess-source-phase-tools", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	sess.AddToolResult("source-1", "http_fetch", "HTTP 200 OK\n<html>Example Domain</html>", false)
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}}

	instruction, constrained := constrainRequestToolsForArtifactWritePhase(sess, req)
	if !constrained {
		t.Fatal("expected artifact-write phase to narrow request tools")
	}
	if !strings.Contains(instruction, "Source-read evidence has already been collected") {
		t.Fatalf("instruction = %q, want source-read phase message", instruction)
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "write_file" {
		t.Fatalf("tools = %#v, want only write_file", req.Tools)
	}
}

func TestConstrainRequestToolsForDirectArtifactWriteTurn(t *testing.T) {
	sess := NewSession("sess-direct-artifact-tools", "agent-1", "TestBot")
	sess.SetExpectedArtifactPaths([]string{"tmp/acme-interview-prep-soak.md"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}}

	instruction, constrained := constrainRequestToolsForArtifactWritePhase(sess, req)
	if !constrained {
		t.Fatal("expected direct artifact write turn to narrow request tools")
	}
	if !strings.Contains(instruction, "known destination path") {
		t.Fatalf("instruction = %q, want known destination path message", instruction)
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "write_file" {
		t.Fatalf("tools = %#v, want only write_file", req.Tools)
	}
}

func TestLoop_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately.

	mock := &mockCompleter{
		responses: []*llm.Response{{Content: "should not reach"}},
	}
	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("hi")

	_, err := loop.Run(ctx, session)
	if err == nil {
		t.Error("expected context cancellation error")
	}
}

func TestLoop_TEORReflectDisablesToolsAfterObservation(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "The tool returned hello."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-teor-1", "agent-1", "TestBot")
	session.AddUserMessage("run the tool and tell me what happened")

	ctx := context.Background()
	ctx = core.WithModelOverride(ctx, "ollama/phi4-mini:latest")
	ctx = core.WithNoEscalate(ctx)
	ctx = core.WithModelCallTimeout(ctx, 42*time.Second)
	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "The tool returned hello." {
		t.Fatalf("result = %q, want final reflected answer", result)
	}
	if len(mock.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(mock.requests))
	}
	if len(mock.requests[0].Tools) == 0 {
		t.Fatal("initial think request unexpectedly had no tools")
	}
	if len(mock.requests[1].Tools) != 0 {
		t.Fatalf("reflect request tools = %d, want 0", len(mock.requests[1].Tools))
	}
	for i, req := range mock.requests {
		if req.Model != "ollama/phi4-mini:latest" {
			t.Fatalf("request[%d] model = %q, want benchmark override", i, req.Model)
		}
		if !req.NoEscalate {
			t.Fatalf("request[%d] NoEscalate = false, want true", i)
		}
		if req.ModelCallTimeout != 42*time.Second {
			t.Fatalf("request[%d] timeout = %s, want 42s", i, req.ModelCallTimeout)
		}
	}
	// Contract: reflect request layers the TOTOF brief as a TRAILING
	// SYSTEM OVERLAY on top of full conversation history rather than
	// replacing history with a synthetic 2-message scaffold. The brief
	// (reflect instruction + TOTOF.Render()) lands as system messages at
	// the END of the request so it stays prominent as the model's most
	// recent contextual instruction. See R-AGENT-195 / R-AGENT-199.
	foundReflectInstruction := false
	foundTOTOFTask := false
	foundOriginalUserTask := false
	for _, msg := range mock.requests[1].Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "Post-observation reflection mode") {
			foundReflectInstruction = true
		}
		if msg.Role == "system" && strings.Contains(msg.Content, "TASK") && strings.Contains(msg.Content, "KEY TOOL OUTCOMES") {
			foundTOTOFTask = true
		}
		if msg.Role == "user" && strings.Contains(msg.Content, "run the tool and tell me what happened") {
			foundOriginalUserTask = true
		}
	}
	if !foundReflectInstruction {
		t.Fatal("reflect request missing reflection contract system message")
	}
	if !foundTOTOFTask {
		t.Fatal("reflect request missing TOTOF payload (must be a trailing system overlay, not a synthetic user message)")
	}
	if !foundOriginalUserTask {
		t.Fatal("reflect request missing original user message — history was replaced instead of layered (regression)")
	}
}

func TestLoop_TEORReflectEmptyFinalizesFromObservedToolEvidence(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: ""},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-teor-empty-reflect", "agent-1", "TestBot")
	session.AddUserMessage("run the tool and summarize the result")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(result) != "hello" {
		t.Fatalf("result = %q, want observed tool evidence", result)
	}
	if session.LastAssistantContent() != "hello" {
		t.Fatalf("last assistant = %q, want observed tool evidence", session.LastAssistantContent())
	}
	if session.LastAssistantPhase() != "reflect" {
		t.Fatalf("last assistant phase = %q, want reflect", session.LastAssistantPhase())
	}
}

func TestLoop_TEORReflectAnswerWinsOverToolCallPreludeAndStatusOnlyWebEvidence(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "http_fetch",
			Description: "fetch a URL",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Content: "Let me check what route that resolves to.",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "http_fetch",
						Arguments: `{"url":"https://apis.google.com"}`,
					},
				}},
			},
			{Content: "I could not retrieve route-specific details from the link, so I cannot make a grounded recommendation about this ride yet."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&namedTestTool{name: "http_fetch"})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-teor-status-only-web", "agent-1", "TestBot")
	session.AddUserMessage("I'm thinking about taking this motorcycle trip today: https://maps.app.goo.gl/8jfsTisSnqoueth68. What do you think?")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationWebRead)})

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "could not retrieve route-specific details") {
		t.Fatalf("result = %q, want reflected answer", result)
	}
	for _, forbidden := range []string{
		"Let me check what route that resolves to",
		"Observed web evidence",
		"HTTP 200 OK",
		"https://apis.google.com",
	} {
		if strings.Contains(result, forbidden) {
			t.Fatalf("result leaked %q instead of preserving reflected answer: %q", forbidden, result)
		}
	}
	if got := session.LastAssistantPhase(); got != "reflect" {
		t.Fatalf("last assistant phase = %q, want reflect", got)
	}
}

func TestLoop_TEORReflectMayExplicitlyReopenExecution(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "CONTINUE_EXECUTION\nNeed one more execution step to finish the task."},
			{Content: "Done after explicit continuation."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-teor-2", "agent-1", "TestBot")
	session.AddUserMessage("perform the task completely")

	ctx := context.Background()
	ctx = core.WithModelOverride(ctx, "deepseek/deepseek-v4-flash")
	ctx = core.WithNoEscalate(ctx)
	ctx = core.WithModelCallTimeout(ctx, 90*time.Second)
	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done after explicit continuation." {
		t.Fatalf("result = %q, want continued final answer", result)
	}
	if len(mock.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(mock.requests))
	}
	if len(mock.requests[1].Tools) != 0 {
		t.Fatalf("reflect request tools = %d, want 0", len(mock.requests[1].Tools))
	}
	if len(mock.requests[2].Tools) == 0 {
		t.Fatal("post-reflection think request unexpectedly had no tools")
	}
	for i, req := range mock.requests {
		if req.Model != "deepseek/deepseek-v4-flash" {
			t.Fatalf("request[%d] model = %q, want benchmark override", i, req.Model)
		}
		if !req.NoEscalate {
			t.Fatalf("request[%d] NoEscalate = false, want true", i)
		}
		if req.ModelCallTimeout != 90*time.Second {
			t.Fatalf("request[%d] timeout = %s, want 90s", i, req.ModelCallTimeout)
		}
	}
	// Contract: continuation think request layers the continuation
	// brief as a TRAILING SYSTEM OVERLAY on top of full conversation
	// history (including prior assistant tool_calls and tool results).
	// See R-AGENT-196 / R-AGENT-199.
	foundContinuationInstruction := false
	foundRemainingWork := false
	foundOriginalUserTask := false
	for _, msg := range mock.requests[2].Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "Post-observation continuation mode") {
			foundContinuationInstruction = true
		}
		if msg.Role == "system" && strings.Contains(msg.Content, "REMAINING WORK") {
			foundRemainingWork = true
		}
		if msg.Role == "user" && strings.Contains(msg.Content, "perform the task completely") {
			foundOriginalUserTask = true
		}
	}
	if !foundContinuationInstruction {
		t.Fatal("post-reflection continuation request missing continuation contract system message")
	}
	if !foundRemainingWork {
		t.Fatal("post-reflection continuation request missing canonical continuation payload (must be a trailing system overlay)")
	}
	if !foundOriginalUserTask {
		t.Fatal("post-reflection continuation request missing original user message — history was replaced instead of layered (regression)")
	}
	if got := session.LastAssistantContent(); got != "Done after explicit continuation." {
		t.Fatalf("last assistant content = %q, want continued final answer", got)
	}
	// CONTINUE_EXECUTION sentinel must NEVER be persisted to session history.
	// With prefix-only detection, a model that emitted prose before the
	// sentinel would leak the entire response (sentinel and all) into chat.
	for _, msg := range session.Messages() {
		if strings.Contains(msg.Content, reflectContinuePrefix) {
			t.Fatalf("session message contained literal %q sentinel: %q (regression — sentinel must be consumed by framework, never persisted)", reflectContinuePrefix, msg.Content)
		}
	}
}

func TestLoop_SuppressesPlaceholderContentForToolCalls(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Content: "[assistant message]",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "Done."},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("check something")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want %q", result, "Done.")
	}

	msgs := session.Messages()
	if len(msgs) < 3 {
		t.Fatalf("expected at least 3 messages, got %d", len(msgs))
	}
	if msgs[1].Role != "assistant" {
		t.Fatalf("message[1].Role = %q, want assistant", msgs[1].Role)
	}
	if msgs[1].Content != "" {
		t.Fatalf("placeholder assistant content leaked into history: %q", msgs[1].Content)
	}
	if len(msgs[1].ToolCalls) != 1 {
		t.Fatalf("assistant tool call count = %d, want 1", len(msgs[1].ToolCalls))
	}
}

func TestLoop_TerminatesSameRouteNoProgressChurn(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "[agent message]"},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "[agent message]"},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "[agent message]"},
		},
	}
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 2
	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(cfg, deps)
	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("create a note")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "" {
		t.Fatalf("expected no fabricated termination content, got %q", result)
	}
	if got := loop.DoneReason(); got != "loop terminated: same-route no-progress churn" {
		t.Fatalf("done reason = %q", got)
	}
	if got := obs.summary["termination_cause"]; got != "same_route_no_progress" {
		t.Fatalf("termination_cause = %v, want same_route_no_progress", got)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "loop_terminated" {
			found = true
			if got := ev.details["reason_code"]; got != "same_route_no_progress" {
				t.Fatalf("reason_code = %v, want same_route_no_progress", got)
			}
			if got := ev.details["route"]; got != "moonshot/kimi-k2-turbo-preview" {
				t.Fatalf("route = %v", got)
			}
		}
	}
	if !found {
		t.Fatal("expected loop_terminated event")
	}
}

func TestLoop_PersistsToolExecutionAndIncrementsRCACounter(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"hello"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("say hello")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-1"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if len(recorder.records) != 1 {
		t.Fatalf("records = %d, want 1", len(recorder.records))
	}
	if recorder.records[0].TurnID != "turn-1" {
		t.Fatalf("turn id = %q", recorder.records[0].TurnID)
	}
	if recorder.records[0].Status != "success" {
		t.Fatalf("status = %q, want success", recorder.records[0].Status)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_finished" {
			found = true
			if got := ev.details["tool_name"]; got != "echo" {
				t.Fatalf("tool_name = %v", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_finished event")
	}
	if got := obs.summary["tool_call_count"]; got != 1 {
		t.Fatalf("tool_call_count = %v, want 1", got)
	}
}

func TestLoop_PassesDatabaseStoreIntoToolContext(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &storeAwareTool{}
	tools := NewToolRegistry()
	tools.Register(tool)

	completer := &mockCompleter{responses: []*llm.Response{
		{
			ToolCalls: []llm.ToolCall{{
				ID:   "call-1",
				Type: "function",
				Function: llm.ToolCallFunc{
					Name:      "cron",
					Arguments: `{"action":"create","name":"quiet ticker","schedule":"*/5 * * * *","task":"heartbeat"}`,
				},
			}},
			FinishReason: "tool_calls",
		},
		{
			Content:      "Created cron job \"quiet ticker\" (schedule=*/5 * * * *)",
			FinishReason: "stop",
		},
	}}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     completer,
		Tools:   tools,
		Store:   store,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess", "agent", "Duncan")
	session.AddUserMessage("schedule quiet ticker to run heartbeat")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("loop run failed: %v", err)
	}
	if !tool.sawStore {
		t.Fatal("tool context did not receive the authoritative database store")
	}
}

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

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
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

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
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

func TestLoop_SuppressesReplayOfSuccessfulSideEffectingToolCalls(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# test"}`,
					},
				}},
			},
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# test"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	tool := &replayProtectedTestTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("write the note")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-replay"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if tool.calls != 1 {
		t.Fatalf("tool Execute called %d times, want 1", tool.calls)
	}
	if len(recorder.records) != 2 {
		t.Fatalf("records = %d, want 2", len(recorder.records))
	}
	if recorder.records[0].Status != "success" {
		t.Fatalf("first record status = %q, want success", recorder.records[0].Status)
	}
	if recorder.records[1].Status != "suppressed_replay" {
		t.Fatalf("second record status = %q, want suppressed_replay", recorder.records[1].Status)
	}
	if got := obs.summary["replay_suppression_count"]; got != 1 {
		t.Fatalf("replay_suppression_count = %v, want 1", got)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_replay_suppressed" {
			found = true
			if got := ev.details["tool_name"]; got != "obsidian_write" {
				t.Fatalf("tool_name = %v", got)
			}
			if got := ev.details["prior_success_count"]; got != 1 {
				t.Fatalf("prior_success_count = %v, want 1", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_replay_suppressed event")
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
	deps := LoopDeps{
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

func TestLoop_ExecutesTextFallbackToolCallThroughCanonicalPath(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "gemma3",
				Provider: "ollama",
				Content:  "```json\n{\"tool_call\":{\"name\":\"recall_memory\",\"params\":{}}}\n```",
			},
			{Model: "gemma3", Provider: "ollama", Content: "Found release checklist notes."},
		},
	}
	reg := NewToolRegistry()
	tool := &readOnlySearchTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "recall_memory",
			Description: "Search memories",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  contextBuilder,
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.SetSelectedToolDefs([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "recall_memory",
			Description: "Search memories",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})
	session.AddUserMessage("review your memories for something proactive")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-text-fallback-tool"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Found release checklist notes." {
		t.Fatalf("result = %q", result)
	}
	if tool.calls != 1 {
		t.Fatalf("tool Execute called %d times, want 1", tool.calls)
	}
	if !strings.Contains(tool.lastArgs, "review your memories for something proactive") {
		t.Fatalf("tool args = %q, want query normalized from current user request", tool.lastArgs)
	}
	if len(recorder.records) != 1 || recorder.records[0].ToolName != "recall_memory" {
		t.Fatalf("expected one recorded recall_memory call, got %+v", recorder.records)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "text_fallback_tool_call_parsed" {
			found = true
			if got := ev.details["tool_name"]; got != "recall_memory" {
				t.Fatalf("tool_name = %v, want recall_memory", got)
			}
			if got := ev.details["selected"]; got != true {
				t.Fatalf("selected = %v, want true", got)
			}
		}
	}
	if !found {
		t.Fatal("expected text_fallback_tool_call_parsed event")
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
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
	deps := LoopDeps{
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
	session.Authority = core.AuthorityCreator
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

func quoteJSONString(t *testing.T, s string) string {
	t.Helper()
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal string: %v", err)
	}
	return string(encoded)
}

func TestLoop_SuppressesReplayOfSuccessfulSideEffectingToolCallsByProtectedResource(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# first"}`,
					},
				}},
			},
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# second"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	tool := &replayProtectedTestTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("write and then rewrite the note")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-replay-resource"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if tool.calls != 1 {
		t.Fatalf("tool Execute called %d times, want 1", tool.calls)
	}
	if len(recorder.records) != 2 {
		t.Fatalf("records = %d, want 2", len(recorder.records))
	}
	if recorder.records[1].Status != "suppressed_replay" {
		t.Fatalf("second record status = %q, want suppressed_replay", recorder.records[1].Status)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_replay_suppressed" {
			found = true
			if got := ev.details["protected_resource"]; got != "note.md" {
				t.Fatalf("protected_resource = %v, want note.md", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_replay_suppressed event")
	}
}

func TestLoop_SuppressesReplayFromSessionHistoryAcrossFreshLoop(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# second"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	tool := &replayProtectedTestTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("write the note")
	session.AddAssistantMessage("", []llm.ToolCall{{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "obsidian_write",
			Arguments: `{"path":"note.md","content":"# first"}`,
		},
	}})
	proof := agenttools.NewArtifactProof("obsidian_note", "note.md", "# first", false)
	session.AddToolResultWithMetadata("call-1", "obsidian_write", proof.Output(), proof.Metadata(), false)
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-replay-history"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if tool.calls != 0 {
		t.Fatalf("tool Execute called %d times, want 0 because replay should be suppressed from history", tool.calls)
	}
	if len(recorder.records) == 0 || recorder.records[0].Status != "suppressed_replay" {
		t.Fatalf("expected suppressed_replay record, got %+v", recorder.records)
	}
}

func TestLoop_TerminatesExploratoryToolChurnOnDirectExecutionTurns(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "recall_memory",
						Arguments: `{"query":"deploy workflow"}`,
					},
				}},
			},
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "recall_memory",
						Arguments: `{"query":"deploy rollback"}`,
					},
				}},
			},
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-3",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "recall_memory",
						Arguments: `{"query":"deploy canary"}`,
					},
				}},
			},
		},
	}
	reg := NewToolRegistry()
	tool := &readOnlySearchTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 2
	loop := NewLoop(cfg, LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("create the deployment workflow file")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(strings.ToLower(result), "gathering context without taking action") {
		t.Fatalf("result = %q, want exploratory churn explanation", result)
	}
	if got := loop.DoneReason(); got != "loop terminated: exploratory read-only tool churn" {
		t.Fatalf("done reason = %q", got)
	}
	if tool.calls != 2 {
		t.Fatalf("tool Execute called %d times, want 2 before suppression", tool.calls)
	}
	if len(recorder.records) != 2 {
		t.Fatalf("records = %d, want 2", len(recorder.records))
	}
	if got := obs.summary["termination_cause"]; got != "exploratory_tool_churn" {
		t.Fatalf("termination_cause = %v, want exploratory_tool_churn", got)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "loop_terminated" {
			found = true
			if got := ev.details["reason_code"]; got != "exploratory_tool_churn" {
				t.Fatalf("reason_code = %v, want exploratory_tool_churn", got)
			}
			if got := ev.details["exploration_streak"]; got != 2 {
				t.Fatalf("exploration_streak = %v, want 2", got)
			}
			if got := ev.details["tool_name"]; got != "recall_memory" {
				t.Fatalf("tool_name = %v, want recall_memory", got)
			}
		}
	}
	if !found {
		t.Fatal("expected loop_terminated event")
	}
}

func TestLoop_RetriesPlaceholderOnlyFinalResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "[assistant message]"},
			{Content: "Actual answer."},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("what's new?")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Actual answer." {
		t.Fatalf("result = %q, want %q", result, "Actual answer.")
	}

	msgs := session.Messages()
	if len(msgs) != 2 {
		t.Fatalf("message count = %d, want 2", len(msgs))
	}
	if msgs[1].Content != "Actual answer." {
		t.Fatalf("assistant content = %q, want %q", msgs[1].Content, "Actual answer.")
	}
}

func TestLoop_RetriesAgentMessagePlaceholderOnlyFinalResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "[agent message]"},
			{Content: "Actual answer."},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("create the note")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Actual answer." {
		t.Fatalf("result = %q, want %q", result, "Actual answer.")
	}
}

func TestLoop_RetriesPromissoryOnlyDirectExecutionResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "Let me check what's inside the workspace right now."},
			{Content: "42"},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("Count markdown files recursively in the workspace and return only the number.")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	session.SetTurnEnvelopePolicy("standard", "focused_inspection", "test")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "42" {
		t.Fatalf("result = %q, want %q", result, "42")
	}

	msgs := session.Messages()
	if len(msgs) != 2 {
		t.Fatalf("message count = %d, want 2", len(msgs))
	}
	if strings.Contains(strings.ToLower(msgs[1].Content), "let me check") {
		t.Fatalf("promissory filler leaked into history: %q", msgs[1].Content)
	}
}

func TestLoop_FocusedInspectionEvidenceDoesNotCountAsExploratoryChurn(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "glob_files",
						Arguments: `{"path":".","pattern":"*.md"}`,
					},
				}},
			},
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "glob_files",
						Arguments: `{"path":".","pattern":"*.txt"}`,
					},
				}},
			},
			{Content: "2"},
		},
	}
	reg := NewToolRegistry()
	tool := &inspectionEvidenceTool{name: "glob_files", count: 2, output: "a.md\nb.md"}
	reg.Register(tool)

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 1
	loop := NewLoop(cfg, LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("Count markdown files recursively in the workspace and return only the number.")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	session.SetTurnEnvelopePolicy("standard", "focused_inspection", "test")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "2" {
		t.Fatalf("result = %q, want %q", result, "2")
	}
	if tool.calls != 2 {
		t.Fatalf("tool calls = %d, want 2", tool.calls)
	}
	if got := loop.DoneReason(); got != "" {
		t.Fatalf("done reason = %q, want empty", got)
	}
}

func TestLoop_FocusedAnalysisAuthoringEvidenceDoesNotCountAsExploratoryChurn(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "glob_files",
						Arguments: `{"path":".","pattern":"*.md"}`,
					},
				}},
			},
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "read_file",
						Arguments: `{"path":"report.md"}`,
					},
				}},
			},
			{Content: "Wrote the requested summary from the inspected source evidence."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&inspectionEvidenceTool{name: "glob_files", count: 3, output: "report.md\nnotes.md\nplan.md"})
	reg.Register(&artifactReadEvidenceTool{name: "read_file", path: "report.md", content: "# Report\n- finding"})

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 1
	loop := NewLoop(cfg, LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("Find the latest report inputs, read the most relevant file, and summarize it in a concise note.")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	session.SetTurnEnvelopePolicy("standard", "focused_analysis_authoring", "test")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "requested summary") {
		t.Fatalf("result = %q, want focused analysis authoring completion", result)
	}
	if got := loop.DoneReason(); got != "" {
		t.Fatalf("done reason = %q, want empty", got)
	}
}

func TestLoop_InspectionRootEvidenceCountsAsProgressEvenWithoutFocusedProfile(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "glob_files",
						Arguments: `{"path":"/repo/docs","pattern":"**/*architecture*"}`,
					},
				}},
			},
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "glob_files",
						Arguments: `{"path":"/repo/docs","pattern":"**/*arch*"}`,
					},
				}},
			},
			{Content: "Observed architecture-gap-report.md and architecture-rules-diagrams.md under the prior docs root."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&inspectionEvidenceTool{name: "glob_files", count: 2, output: "architecture-gap-report.md\narchitecture-rules-diagrams.md"})

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 1
	loop := NewLoop(cfg, LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-prior-root", "agent-1", "TestBot")
	session.AddUserMessage("Follow up on the prior docs root and find architecture docs.")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	session.SetInspectionTargetRoots([]string{"/repo/docs"})
	session.SetInspectionTargetSummary("This turn continues the prior filesystem inspection root: /repo/docs.")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "architecture-gap-report.md") {
		t.Fatalf("result = %q, want synthesized inspection evidence", result)
	}
	if got := loop.DoneReason(); got != "" {
		t.Fatalf("done reason = %q, want empty", got)
	}
}

func TestLoop_FocusedInspectionLargeArtifactReadsDoNotCountAsExploratoryChurn(t *testing.T) {
	longDoc := strings.Repeat("architecture evidence\n", 180)
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "read_file",
						Arguments: `{"path":"docs/architecture-gap-report.md"}`,
					},
				}},
			},
			{
				Model:    "gpt-4o-mini",
				Provider: "openai",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "read_file",
						Arguments: `{"path":"docs/architecture-rules-diagrams.md"}`,
					},
				}},
			},
			{Content: "The architecture documentation partially aligns with the implementation; the main gap is route ownership."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&artifactReadEvidenceTool{name: "read_file", path: "docs/architecture-gap-report.md", content: longDoc})

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 1
	loop := NewLoop(cfg, LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("Locate the architecture documentation, read it, compare it directly with the code, and summarize alignment.")
	session.SetTaskVerificationHints("task", "complex", "execute_directly", nil)
	session.SetTurnEnvelopePolicy("standard", "focused_inspection", "test")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "architecture documentation") {
		t.Fatalf("result = %q, want architecture review completion", result)
	}
	if got := loop.DoneReason(); got != "" {
		t.Fatalf("done reason = %q, want empty", got)
	}
}

func TestValidateMutationToolContract_BlocksUngroundedCronPayload(t *testing.T) {
	sess := session.New("sess-cron-contract", "agent", "Agent")
	sess.AddUserMessage("schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled")

	output, blocked := validateMutationToolContract("cron", `{"action":"create","schedule":"*/5 * * * *","task":"echo \"Cron heartbeat: $(date)\""}`, sess)
	if !blocked {
		t.Fatal("expected ungrounded invented cron payload to be blocked")
	}
	if !strings.Contains(output, "ask the operator what task should run") {
		t.Fatalf("block output should ask for missing task, got %q", output)
	}
}

func TestValidateMutationToolContract_AllowsGroundedCronPayload(t *testing.T) {
	sess := session.New("sess-cron-contract-grounded", "agent", "Agent")
	sess.AddUserMessage("schedule a cron job named quiet ticker that records tick every 5 minutes")

	output, blocked := validateMutationToolContract("cron", `{"action":"create","schedule":"*/5 * * * *","task":"record tick"}`, sess)
	if blocked {
		t.Fatalf("expected grounded cron payload to pass, got %q", output)
	}
}

func TestValidateMutationToolContract_AllowsAliasPayloadAfterCheckpointTurns(t *testing.T) {
	sess := session.New("sess-cron-contract-alias", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Understood: quiet ticker uses task payload record tick.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint one.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint two.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint three.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	output, blocked := validateMutationToolContract("cron", `{"action":"create","name":"quiet ticker","schedule":"*/5 * * * *","task":"record tick"}`, sess)
	if blocked {
		t.Fatalf("expected alias-grounded cron payload to pass, got %q", output)
	}
}

func TestNormalizeCronCreateArgsFromSession_FillsAliasTask(t *testing.T) {
	sess := session.New("sess-cron-normalize-alias", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick. Do not use shell commands.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint one.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{"action":"create","schedule":"*/5 * * * *"}`, sess)
	if !changed {
		t.Fatal("expected cron create args to be normalized from session alias")
	}
	for _, want := range []string{`"name":"quiet ticker"`, `"task":"record tick"`, `"schedule":"*/5 * * * *"`} {
		if !strings.Contains(normalized, want) {
			t.Fatalf("normalized args missing %s: %s", want, normalized)
		}
	}
}

func TestNormalizeCronCreateArgsFromSession_FillsEmptyAliasCreate(t *testing.T) {
	sess := session.New("sess-cron-normalize-empty-alias", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{}`, sess)
	if !changed {
		t.Fatal("expected empty cron args to be normalized from explicit alias create request")
	}
	for _, want := range []string{`"action":"create"`, `"name":"quiet ticker"`, `"task":"record tick"`, `"schedule":"*/5 * * * *"`} {
		if !strings.Contains(normalized, want) {
			t.Fatalf("normalized args missing %s: %s", want, normalized)
		}
	}
}

func TestNormalizeCronCreateArgsFromSession_DoesNotInventWithoutAlias(t *testing.T) {
	sess := session.New("sess-cron-normalize-no-alias", "agent", "Agent")
	sess.AddUserMessage("Create a cron job every 5 minutes.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{"action":"create","schedule":"*/5 * * * *"}`, sess)
	if changed {
		t.Fatalf("unexpected normalization without explicit alias, got %s", normalized)
	}
}

func TestNormalizeCronCreateArgsFromSession_ReplacesUngroundedAliasTaskAndDropsBadLimit(t *testing.T) {
	sess := session.New("sess-cron-normalize-ungrounded-alias-task", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{"action":"create","name":"quiet ticker","schedule":"*/5 * * * *","task":"CREATE TABLE tick (id SERIAL)","limit":"-1"}`, sess)
	if !changed {
		t.Fatal("expected ungrounded alias task to be replaced from explicit session alias")
	}
	for _, want := range []string{`"name":"quiet ticker"`, `"task":"record tick"`, `"schedule":"*/5 * * * *"`} {
		if !strings.Contains(normalized, want) {
			t.Fatalf("normalized args missing %s: %s", want, normalized)
		}
	}
	if strings.Contains(normalized, `"limit"`) || strings.Contains(normalized, "CREATE TABLE") {
		t.Fatalf("normalized args retained invalid limit or ungrounded task: %s", normalized)
	}
}

func TestTurnProfileCountsReadOnlyEvidenceAsProgress_FocusedSourceCode(t *testing.T) {
	if !turnProfileCountsReadOnlyEvidenceAsProgress("focused_source_code") {
		t.Fatal("focused source code profile should count bounded read-only evidence as progress")
	}
}

// TestLoop_ApprovalManagerBlocksToolBeforeRegistry verifies the v1.0.8
// wiring: when ApprovalManager.ClassifyTool reports ToolBlocked, the
// loop must short-circuit BEFORE dispatching to the tool registry,
// emit a `tool_call_blocked_by_approval` observer event, and never
// invoke the underlying tool.
func TestLoop_ApprovalManagerBlocksToolBeforeRegistry(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-blocked",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "bash",
						Arguments: `{"command":"echo hi"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Halted."},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	recorder := &recordingToolCallRecorder{}
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:      true,
		BlockedTools: []string{"bash"},
	})
	deps := LoopDeps{
		LLM:       mock,
		Tools:     reg,
		Recorder:  recorder,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	sess := NewSession("sess-blocked", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	})
	sess.AddUserMessage("run a command")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-blocked"), obs)

	result, err := loop.Run(ctx, sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Halted." {
		t.Fatalf("result = %q, want Halted.", result)
	}
	if bash.calls != 0 {
		t.Fatalf("bash invoked %d times despite block, want 0", bash.calls)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_blocked_by_approval" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected tool_call_blocked_by_approval event, got %+v", obs.events)
	}
}

// TestLoop_ApprovalManagerGatedToolStillExecutes verifies the
// transitional gating contract: until the human-in-the-loop approval
// path is wired through the API layer, gated tools execute with a
// warning observer event so operators can see the call in audit logs.
func TestLoop_ApprovalManagerGatedToolStillExecutes(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-gated",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "bash",
						Arguments: `{"command":"echo hi"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"bash"},
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-gated", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	})
	sess.AddUserMessage("run a command")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-gated"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bash.calls != 1 {
		t.Fatalf("gated tool calls = %d, want 1", bash.calls)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_gated" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected tool_call_gated event, got %+v", obs.events)
	}
}

func TestLoop_ReflectPreservesChatHistory(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "Reflection finalized."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-reflect-history", "agent-1", "TestBot")
	session.AddUserMessage("run echo and reflect")

	_, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 2 {
		t.Fatalf("requests = %d, want >= 2", len(mock.requests))
	}
	refReq := mock.requests[1]
	var sawUser, sawAssistantTool, sawTool bool
	for _, msg := range refReq.Messages {
		switch msg.Role {
		case "user":
			if strings.Contains(msg.Content, "run echo and reflect") {
				sawUser = true
			}
		case "assistant":
			if len(msg.ToolCalls) > 0 {
				sawAssistantTool = true
			}
		case "tool":
			if strings.Contains(msg.Content, "hello") {
				sawTool = true
			}
		}
	}
	if !sawUser {
		t.Fatal("reflect request missing original user turn (R-AGENT-195)")
	}
	if !sawAssistantTool {
		t.Fatal("reflect request missing assistant tool-call message from history (R-AGENT-195)")
	}
	if !sawTool {
		t.Fatal("reflect request missing tool result message from history (R-AGENT-195)")
	}
}

func TestLoop_ReflectPreservesWorkingMemoryContext(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetMemory("[Active Memory]\n\n[Working State]\n- durable task: audit skill use regression")
	contextBuilder.SetMemoryIndex("[Memory Index]\n- recall_memory(\"skill-regression\")")
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "Reflection finalized with memory intact."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-reflect-memory", "agent-1", "TestBot")
	session.AddUserMessage("run echo and keep our working memory")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 2 {
		t.Fatalf("requests = %d, want >= 2", len(mock.requests))
	}
	assertRequestContainsOrderedSystemContext(t, mock.requests[1], "[Working State]", "[Memory Index]", "FINALIZATION INSTRUCTION")
}

func TestLoop_ContinuationPreservesChatHistory(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "CONTINUE_EXECUTION\nNeed another step."},
			{Content: "Finished after continuation."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-continuation-history", "agent-1", "TestBot")
	session.AddUserMessage("perform the task")

	_, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 3 {
		t.Fatalf("requests = %d, want >= 3", len(mock.requests))
	}
	contReq := mock.requests[2]
	var sawUser, sawAssistantTool, sawTool bool
	for _, msg := range contReq.Messages {
		switch msg.Role {
		case "user":
			if strings.Contains(msg.Content, "perform the task") {
				sawUser = true
			}
		case "assistant":
			if len(msg.ToolCalls) > 0 {
				sawAssistantTool = true
			}
		case "tool":
			if strings.Contains(msg.Content, "hello") {
				sawTool = true
			}
		}
	}
	if !sawUser || !sawAssistantTool || !sawTool {
		t.Fatalf("continuation request missing history: user=%v assistant_tool=%v tool=%v (R-AGENT-196)", sawUser, sawAssistantTool, sawTool)
	}
}

func TestLoop_ContinuationPreservesWorkingMemoryContext(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetMemory("[Active Memory]\n\n[Working State]\n- durable task: continue after reflection")
	contextBuilder.SetMemoryIndex("[Memory Index]\n- recall_memory(\"continuation-regression\")")
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "CONTINUE_EXECUTION\nNeed one more bounded pass."},
			{Content: "Finished after continuation with memory intact."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-continuation-memory", "agent-1", "TestBot")
	session.AddUserMessage("perform the task and preserve memory")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 3 {
		t.Fatalf("requests = %d, want >= 3", len(mock.requests))
	}
	assertRequestContainsOrderedSystemContext(t, mock.requests[2], "[Working State]", "[Memory Index]", "CONTINUATION INSTRUCTION")
}

func assertRequestContainsOrderedSystemContext(t *testing.T, req *llm.Request, memoryNeedle, indexNeedle, overlayNeedle string) {
	t.Helper()
	memoryIdx, indexIdx, overlayIdx := -1, -1, -1
	for i, msg := range req.Messages {
		if msg.Role != "system" {
			continue
		}
		if strings.Contains(msg.Content, memoryNeedle) {
			memoryIdx = i
		}
		if strings.Contains(msg.Content, indexNeedle) {
			indexIdx = i
		}
		if strings.Contains(msg.Content, overlayNeedle) {
			overlayIdx = i
		}
	}
	if memoryIdx < 0 {
		t.Fatalf("request missing working-memory context %q (R-AGENT-202)", memoryNeedle)
	}
	if indexIdx < 0 {
		t.Fatalf("request missing memory index %q (R-AGENT-202)", indexNeedle)
	}
	if overlayIdx < 0 {
		t.Fatalf("request missing trailing overlay %q", overlayNeedle)
	}
	if memoryIdx >= overlayIdx || indexIdx >= overlayIdx {
		t.Fatalf("memory/index must precede trailing overlay: memory=%d index=%d overlay=%d", memoryIdx, indexIdx, overlayIdx)
	}
}

func assertReflectMidMessageContinueLeavesNoSentinelInSession(t *testing.T) {
	t.Helper()
	assertReflectContinueLeavesNoSentinelInSession(t, "sess-mid-sentinel", "The observation window looks incomplete.\nCONTINUE_EXECUTION need one more evidence pass")
}

func assertReflectContinueLeavesNoSentinelInSession(t *testing.T, sessionID, reflectContent string) {
	t.Helper()
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: reflectContent},
			{Content: "All evidence collected; done."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession(sessionID, "agent-1", "TestBot")
	session.AddUserMessage("run tool then finish")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "All evidence collected; done." {
		t.Fatalf("result = %q", result)
	}
	if len(mock.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(mock.requests))
	}
	for _, msg := range session.Messages() {
		if strings.Contains(msg.Content, reflectContinuePrefix) {
			t.Fatalf("sentinel leaked into session: %q (R-AGENT-197)", msg.Content)
		}
	}
}

func TestLoop_ReflectDetectsMidMessageContinueExecution(t *testing.T) {
	assertReflectMidMessageContinueLeavesNoSentinelInSession(t)
}

func TestLoop_ReflectDetectsInlineContinueExecution(t *testing.T) {
	assertReflectContinueLeavesNoSentinelInSession(t, "sess-inline-sentinel", "The observation window looks incomplete. CONTINUE_EXECUTION need one more evidence pass")
}

func TestLoop_ReflectPromissoryExecutionContinuesInsteadOfFinalizing(t *testing.T) {
	assertReflectContinueLeavesNoSentinelInSession(t, "sess-promissory-reflect", "The first page did not contain the exact score.\n\nNext, I will continue by using the browser tool to extract the score.")
}

func TestLoop_ReflectEmbeddedPromissoryExecutionContinuesInsteadOfFinalizing(t *testing.T) {
	assertReflectContinueLeavesNoSentinelInSession(t, "sess-embedded-promissory-reflect", "The preliminary fetch did not provide the actual score. I will now proceed to use the browser tool to extract the relevant information.\n\nContinuing execution to extract the score.")
}

func TestLoop_ReflectOpenCodeEvidenceIssueContinuesWithoutMagicPhrase(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "The architecture documentation outlines several principles. The code implementation should be checked against those principles.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-open-code-evidence", "agent-1", "TestBot")
	session.AddUserMessage("review the architecture documentation and compare it directly with the code")
	docProof := agenttools.NewArtifactReadProof("workspace_file", "/Users/jmachen/code/roboticus/ARCHITECTURE.md", "# architecture")
	session.AddToolResultWithMetadata("call-doc", "read_file", "# architecture", docProof.Metadata(), false)
	session.AddSystemMessage("Your previous response was rejected by the task_deferral guard: architecture review finalized without code-side comparison evidence.")

	action, err := loop.reflect(context.Background(), session)
	if err != nil {
		t.Fatalf("reflect: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for unresolved code-side evidence issue")
	}
	if !strings.Contains(artifact.RemainingWork, "code-side comparison evidence") {
		t.Fatalf("remaining work = %q, want code-side evidence issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "architecture documentation outlines") {
		t.Fatalf("reflection final content was persisted despite unresolved evidence issue: %q", got)
	}
}

func TestLoop_ReflectMissingArtifactWriteProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "The dossier has been successfully created and written to your Obsidian vault.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-missing-artifact-proof", "agent-1", "TestBot")
	session.AddUserMessage("Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	session.AddToolResult("call-search", "browser_navigate", "Metacritic page loaded", false)

	action, err := loop.reflect(context.Background(), session)
	if err != nil {
		t.Fatalf("reflect: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing artifact-write proof")
	}
	if !strings.Contains(artifact.RemainingWork, "artifact-write proof") {
		t.Fatalf("remaining work = %q, want artifact-write proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "successfully created") {
		t.Fatalf("reflection false success was persisted despite missing proof: %q", got)
	}
}

func TestLoop_ThinkMissingArtifactWriteProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "I drafted the Acme interview prep note and saved it in your vault.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-think-missing-artifact-proof", "agent-1", "TestBot")
	session.AddUserMessage("Create a Acme interview prep note in my Obsidian vault.")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})

	action, err := loop.think(context.Background(), session)
	if err != nil {
		t.Fatalf("think: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing artifact-write proof")
	}
	if !strings.Contains(artifact.RemainingWork, "artifact-write proof") {
		t.Fatalf("remaining work = %q, want artifact-write proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "saved it") {
		t.Fatalf("think false write success was persisted despite missing proof: %q", got)
	}
}

func TestLoop_ThinkMissingWebReadProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "Error: Required live web evidence was not produced. Selected web-read tools were available, but no successful web-read tool call completed for this turn.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-think-missing-web-proof", "agent-1", "TestBot")
	session.AddUserMessage("What is the current weather in Meyrin, Switzerland?")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationWebRead)})
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}})

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	action, err := loop.think(ctx, session)
	if err != nil {
		t.Fatalf("think: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing web-read proof")
	}
	if !strings.Contains(artifact.RemainingWork, "web-read proof") {
		t.Fatalf("remaining work = %q, want web-read proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "Required live web evidence was not produced") {
		t.Fatalf("generic framework blocker was persisted despite missing proof: %q", got)
	}
	assertRequiredActionEvidenceEvent(t, obs, "think_continues_execution", string(agenttools.OperationWebRead), []string{"http_fetch"})
}

func TestLoop_ReflectMissingWebReadProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "I can't look up live weather conditions or flight statuses.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-reflect-missing-web-proof", "agent-1", "TestBot")
	session.AddUserMessage("What is the current weather in Meyrin, Switzerland?")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationWebRead)})
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}})

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	action, err := loop.reflect(ctx, session)
	if err != nil {
		t.Fatalf("reflect: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing web-read proof")
	}
	if !strings.Contains(artifact.RemainingWork, "web-read proof") {
		t.Fatalf("remaining work = %q, want web-read proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "can't look up") {
		t.Fatalf("reflection false capability denial was persisted despite missing proof: %q", got)
	}
	assertRequiredActionEvidenceEvent(t, obs, "reflection_continues_execution", string(agenttools.OperationWebRead), []string{"http_fetch"})
}

func assertRequiredActionEvidenceEvent(t *testing.T, obs *recordingObserver, eventType, operation string, selectedTools []string) {
	t.Helper()
	for _, ev := range obs.events {
		if ev.eventType != eventType {
			continue
		}
		if got := ev.details["source"]; got != "required_action_evidence" {
			t.Fatalf("source = %v, want required_action_evidence", got)
		}
		if got := ev.details["required_operation"]; got != operation {
			t.Fatalf("required_operation = %v, want %s", got, operation)
		}
		if got := ev.details["proof_present"]; got != false {
			t.Fatalf("proof_present = %v, want false", got)
		}
		if got := ev.details["blocker_present"]; got != false {
			t.Fatalf("blocker_present = %v, want false", got)
		}
		if got := ev.details["continuation_decision"]; got != true {
			t.Fatalf("continuation_decision = %v, want true", got)
		}
		gotTools, ok := ev.details["selected_tool_names"].([]string)
		if !ok {
			t.Fatalf("selected_tool_names type = %T, want []string", ev.details["selected_tool_names"])
		}
		if strings.Join(gotTools, ",") != strings.Join(selectedTools, ",") {
			t.Fatalf("selected_tool_names = %v, want %v", gotTools, selectedTools)
		}
		if got := strings.TrimSpace(fmt.Sprint(ev.details["reason"])); got == "" {
			t.Fatalf("reason is empty")
		}
		return
	}
	t.Fatalf("expected %s required_action_evidence event, got %#v", eventType, obs.events)
}

func TestSynthesizeFromToolResults_ConvertsBlockedArtifactWriteErrorIntoOperatorFacingBlocker(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{})
	session := NewSession("sess-artifact-blocker-synth", "agent-1", "TestBot")
	session.AddUserMessage("write the dossier to /private/roboticus-soak-denied-vault")
	session.AddToolResult("call-1", "obsidian_write", "error: vault_path must be an explicit allowed absolute path: absolute paths must be in allowed_paths list", true)

	got := loop.synthesizeFromToolResults(session)
	if !strings.Contains(strings.ToLower(got), "could not be created") {
		t.Fatalf("synthesized blocker = %q, want operator-facing blocked-write explanation", got)
	}
	if !strings.Contains(strings.ToLower(got), "no verified write was completed") {
		t.Fatalf("synthesized blocker = %q, want explicit unverified-write statement", got)
	}
	if strings.HasPrefix(strings.TrimSpace(got), "Error:") {
		t.Fatalf("synthesized blocker leaked raw error prefix: %q", got)
	}
}

func TestLoop_ReflectNeverPersistsContinueExecutionSentinel(t *testing.T) {
	t.Run("mid_line_sentinel", func(t *testing.T) {
		assertReflectMidMessageContinueLeavesNoSentinelInSession(t)
	})
	t.Run("inline_sentinel", func(t *testing.T) {
		assertReflectContinueLeavesNoSentinelInSession(t, "sess-never-sentinel-inline", "I will continue. CONTINUE_EXECUTION parse the retrieved HTML")
	})
	t.Run("empty_reflect_with_tool_synth", func(t *testing.T) {
		contextBuilder := NewContextBuilder(DefaultContextConfig())
		contextBuilder.SetTools([]llm.ToolDef{{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "echo",
				Description: "echo test tool",
				Parameters:  json.RawMessage(`{"type":"object"}`),
			},
		}})
		mock := &mockCompleter{
			responses: []*llm.Response{
				{
					ToolCalls: []llm.ToolCall{{
						ID:   "call-1",
						Type: "function",
						Function: llm.ToolCallFunc{
							Name:      "echo",
							Arguments: `{"message":"test"}`,
						},
					}},
				},
				{Content: ""},
			},
		}
		reg := NewToolRegistry()
		reg.Register(&testTool{})
		loop := NewLoop(DefaultLoopConfig(), LoopDeps{
			LLM:     mock,
			Tools:   reg,
			Context: contextBuilder,
		})
		session := NewSession("sess-never-sentinel-synth", "agent-1", "TestBot")
		session.AddUserMessage("run echo")
		if _, err := loop.Run(context.Background(), session); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for _, msg := range session.Messages() {
			if strings.Contains(msg.Content, reflectContinuePrefix) {
				t.Fatalf("sentinel in session after synth path: %q (R-AGENT-198)", msg.Content)
			}
		}
	})
}

func TestScrubControlSentinels_RemovesInlineSentinelText(t *testing.T) {
	got := scrubControlSentinels("Useful prefix. CONTINUE_EXECUTION parse the retrieved HTML")
	if got != "Useful prefix." {
		t.Fatalf("scrubControlSentinels() = %q, want prefix only", got)
	}
}

func TestLoop_ReflectBriefRendersFullTOTOFSections(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-totof-sections", "agent-1", "TestBot")
	session.AddUserMessage("invoke echo")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	refReq := mock.requests[1]
	var brief string
	for i := len(refReq.Messages) - 1; i >= 0; i-- {
		m := refReq.Messages[i]
		if m.Role != "system" {
			continue
		}
		if strings.Contains(m.Content, "TASK\n") && strings.Contains(m.Content, "KEY TOOL OUTCOMES") {
			brief = m.Content
			break
		}
	}
	if brief == "" {
		t.Fatal("no trailing TOTOF system brief found (R-AGENT-199)")
	}
	for _, needle := range []string{
		"TASK\n",
		"AUTHORITATIVE OBSERVED RESULTS",
		"KEY TOOL OUTCOMES",
		"FINALIZATION INSTRUCTION",
	} {
		if !strings.Contains(brief, needle) {
			t.Fatalf("TOTOF brief missing %q\n---\n%s", needle, brief)
		}
	}
}

func TestLoop_ReflectStillUsesSynthesizeFallbackOnEmptyContent(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: ""},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-synth-fallback-pin", "agent-1", "TestBot")
	session.AddUserMessage("run the tool and summarize the result")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(result) != "hello" {
		t.Fatalf("result = %q, want observed tool evidence (R-AGENT-200)", result)
	}
	if session.LastAssistantPhase() != "reflect" {
		t.Fatalf("phase = %q, want reflect", session.LastAssistantPhase())
	}
}

// registerLoopTestTool registers a minimal stub tool with the given name into reg.
func registerLoopTestTool(_ *testing.T, reg *ToolRegistry, name string) {
	reg.Register(&namedTestTool{name: name})
}

func TestLoop_RequestToolsHook_HydratesSessionSelectedDefs(t *testing.T) {
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "recall_memory")
	registerLoopTestTool(t, reg, "calendar_read")

	sess := NewSession("sess-request-tools-hook", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	hook := buildRequestToolsHook(context.Background(), sess, reg, nil)
	loaded, unknown := hook([]string{"calendar_read", "nope"})

	if len(loaded) != 1 || loaded[0] != "calendar_read" {
		t.Fatalf("loaded = %v, want [calendar_read]", loaded)
	}
	if len(unknown) != 1 || unknown[0] != "nope" {
		t.Fatalf("unknown = %v, want [nope]", unknown)
	}
	// session selected set now contains both, no drop:
	names := map[string]bool{}
	for _, d := range sess.SelectedToolDefs() {
		names[d.Function.Name] = true
	}
	if !names["calendar_read"] || !names["recall_memory"] {
		t.Fatalf("selected defs after hydration = %v, want recall_memory+calendar_read", sess.SelectedToolDefs())
	}
}

func TestLoop_RequestToolsHook_DeduplicatesAlreadyLoaded(t *testing.T) {
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "recall_memory")

	sess := NewSession("sess-request-tools-dedup", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	hook := buildRequestToolsHook(context.Background(), sess, reg, nil)
	loaded, unknown := hook([]string{"recall_memory"})

	if len(loaded) != 1 || loaded[0] != "recall_memory" {
		t.Fatalf("loaded = %v, want [recall_memory]", loaded)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown = %v, want []", unknown)
	}
	// no duplicate added:
	if count := len(sess.SelectedToolDefs()); count != 1 {
		t.Fatalf("selected defs count = %d, want 1 (no dup)", count)
	}
}

// TestLoop_RequestToolsHook_HydratesBareMCPName verifies the hydration path
// resolves a bare MCP tool name (browser_navigate) to its registered namespaced
// form (mcp__playwright__browser_navigate) and loads it onto the surface — the
// fix for request_tools rejecting bare MCP names ("not in the catalog").
func TestLoop_RequestToolsHook_HydratesBareMCPName(t *testing.T) {
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "mcp__playwright__browser_navigate")

	sess := NewSession("sess-request-tools-mcp", "agent-1", "TestBot")
	hook := buildRequestToolsHook(context.Background(), sess, reg, nil)
	loaded, unknown := hook([]string{"browser_navigate"})

	if len(unknown) != 0 {
		t.Fatalf("bare MCP name should resolve, unknown = %v", unknown)
	}
	if len(loaded) != 1 || loaded[0] != "mcp__playwright__browser_navigate" {
		t.Fatalf("loaded = %v, want [mcp__playwright__browser_navigate]", loaded)
	}
	found := false
	for _, d := range sess.SelectedToolDefs() {
		if d.Function.Name == "mcp__playwright__browser_navigate" {
			found = true
		}
	}
	if !found {
		t.Fatalf("selected defs must contain the namespaced tool after hydration, got %v", sess.SelectedToolDefs())
	}
}

func TestRecallMemory_EmptyArgsBackfillsQueryFromLastUser(t *testing.T) {
	session := NewSession("sess-recall-backfill", "agent-1", "TestBot")
	session.AddUserMessage("what is my seat preference?")
	out, changed := normalizeMemoryRecallArgsFromSession("recall_memory", `{}`, session)
	if !changed {
		t.Fatalf("expected backfill to fire")
	}
	if !strings.Contains(out, "seat preference") {
		t.Fatalf("query not backfilled: %q", out)
	}
}

func TestRecallMemory_BackfillSkippedWhenIDPresent(t *testing.T) {
	session := NewSession("sess-recall-id", "agent-1", "TestBot")
	session.AddUserMessage("what is my seat preference?")
	out, changed := normalizeMemoryRecallArgsFromSession("recall_memory", `{"memory_id":"sem-1"}`, session)
	if changed {
		t.Fatalf("a precise id needs no topic backfill, got changed=%v out=%q", changed, out)
	}
}

func TestProactiveNoEvidence_ReadsRecallMemoryOutput(t *testing.T) {
	msgs := []llm.Message{{Role: "tool", Name: "recall_memory", Content: "No stored memories matched 'x' (internal lookup only)."}}
	out := synthesizeProactiveActionNoEvidenceResult("take proactive action using memories", msgs)
	if out == "" {
		t.Fatalf("expected a synthesized no-evidence observation for recall_memory")
	}
	if strings.Contains(out, "search_memories") {
		t.Fatalf("observation must not name the retired tool: %q", out)
	}
}
