// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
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

type observerEvent struct {
	eventType string
	status    string
	// summary/detail are the human-readable account of the event. They are CAPTURED, not dropped:
	// discarding them here is why an event whose prose said a draft "was not committed" could be
	// recorded verbatim on three paths that shipped that draft as the turn's answer, with nothing
	// in the suite able to see the contradiction.
	summary string
	detail  string
	details map[string]any
	// timed/started record WHICH recorder path produced the event. They matter because the two
	// paths give duration_ms different provenance: a timed event carries the measured elapsed of
	// the work it reports, while a bare milestone's duration is synthesized as the gap since the
	// previous event ended. An event that concludes a non-framework wait (a tool running, an
	// operator deciding) must take the timed path, or that wait is billed to the framework.
	timed   bool
	started time.Time
}

// recordingObserver is written by the goroutine under test and read by the test, so every
// accessor is guarded. It was unguarded while every reader happened to run after the
// goroutine had finished; a test that needs to OBSERVE progress while the turn is still
// running -- which is the only honest way to synchronise on "the wait has begun" -- makes
// that a real data race rather than a latent one.
type recordingObserver struct {
	mu      sync.Mutex
	events  []observerEvent
	summary map[string]any
}

func (r *recordingObserver) RecordEvent(eventType, status, summary, detail string, details map[string]any) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, observerEvent{
		eventType: eventType, status: status, summary: summary, detail: detail, details: details,
	})
	return ""
}

func (r *recordingObserver) RecordTimedEvent(eventType, status, summary, detail string, started time.Time, _ string, details map[string]any) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, observerEvent{
		eventType: eventType, status: status, summary: summary, detail: detail, details: details,
		timed: true, started: started,
	})
	return ""
}

// snapshot returns a copy of the events recorded so far, safe to read while the turn runs.
func (r *recordingObserver) snapshot() []observerEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]observerEvent(nil), r.events...)
}

// sawEvent reports whether an event of this type has been recorded yet.
func (r *recordingObserver) sawEvent(eventType string) bool {
	for _, ev := range r.snapshot() {
		if ev.eventType == eventType {
			return true
		}
	}
	return false
}

func (r *recordingObserver) SetSummaryField(key string, value any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.summary == nil {
		r.summary = make(map[string]any)
	}
	r.summary[key] = value
}

func (r *recordingObserver) IncrementSummaryCounter(key string, delta int) {
	r.mu.Lock()
	defer r.mu.Unlock()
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

func quoteJSONString(t *testing.T, s string) string {
	t.Helper()
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal string: %v", err)
	}
	return string(encoded)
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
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

// registerLoopTestTool registers a minimal stub tool with the given name into reg.
func registerLoopTestTool(_ *testing.T, reg *ToolRegistry, name string) {
	reg.Register(&namedTestTool{name: name})
}
