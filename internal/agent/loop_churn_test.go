// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/llm"
)

func TestLoop_TerminatesSameRouteNoProgressChurn(t *testing.T) {
	// The only route keeps churning. mockCompleter has no HasAlternateRoute, so the loop
	// knows of no other route and must NOT advance (foundation RCA CC-1: failover on a
	// sole provider does harm). The old code avoided the route anyway; the router ignored
	// the avoidance (never strand) and ran the same model again, which spent a full extra
	// churn cycle before the turn terminated. The loop must terminate on the FIRST churn
	// detection, with no advance event.
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "deepseek-v4-flash", Provider: "deepseek", Content: ""},
			{Model: "deepseek-v4-flash", Provider: "deepseek", Content: ""},
			{Model: "deepseek-v4-flash", Provider: "deepseek", Content: ""},
			{Model: "deepseek-v4-flash", Provider: "deepseek", Content: ""},
			{Model: "deepseek-v4-flash", Provider: "deepseek", Content: ""},
		},
	}
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 2
	// Each response is empty with no tool call: it advanced nothing, so it is churn. Model prose is an
	// answer and stands (the answer judge is deleted), so the churn fixture must be empty, not a
	// placeholder string.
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
	// primary_diagnosis, not termination_cause: the recorder's summary switch has no default case, so
	// only keys it handles reach a column. termination_cause was never one of them -- it was recorded
	// solely by the permissive test double, which is why asserting it proved nothing about production.
	if got := obs.summary["primary_diagnosis"]; got != "same_route_no_progress_churn" {
		t.Fatalf("primary_diagnosis = %v, want same_route_no_progress_churn", got)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "loop_terminated" {
			found = true
			if got := ev.details["reason_code"]; got != "same_route_no_progress" {
				t.Fatalf("reason_code = %v, want same_route_no_progress", got)
			}
			if got := ev.details["route"]; got != "deepseek/deepseek-v4-flash" {
				t.Fatalf("route = %v", got)
			}
		}
	}
	if !found {
		t.Fatal("expected loop_terminated event")
	}
	for _, ev := range obs.events {
		if ev.eventType == "route_advanced_on_churn" {
			t.Fatalf("advanced off the only route: %+v", ev.details)
		}
	}
	if mock.callIdx != cfg.MaxSameRouteNoProgress {
		t.Fatalf("inference calls = %d, want %d: a one-route turn must end on the first churn detection", mock.callIdx, cfg.MaxSameRouteNoProgress)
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
						Arguments: `{"query":"deploy canary token=abcdefghijklmnop1234"}`,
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
	// primary_diagnosis, not termination_cause: the recorder's summary switch has no default case, so
	// only keys it handles reach a column. termination_cause was never one of them -- it was recorded
	// solely by the permissive test double, which is why asserting it proved nothing about production.
	if got := obs.summary["primary_diagnosis"]; got != "exploratory_tool_churn" {
		t.Fatalf("primary_diagnosis = %v, want exploratory_tool_churn", got)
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
			// The blocked call never runs, so the tool_calls ledger never sees it. This event is the
			// only record of what the model asked for; without it the 52cb55a5 RCA could not tell which
			// recall was blocked.
			if got := ev.details["tool_call_id"]; got != "call-3" {
				t.Fatalf("tool_call_id = %v, want call-3 (the blocked call)", got)
			}
			// The arguments are recorded with secrets scrubbed: the event lands in the observability
			// store, so a credential the model put in a blocked call must not be persisted in clear.
			if got := ev.details["tool_arguments"]; got != `{"query":"deploy canary token=[REDACTED:secret_kv]"}` {
				t.Fatalf("tool_arguments = %v, want the blocked call's arguments with the secret redacted", got)
			}
		}
	}
	if !found {
		t.Fatal("expected loop_terminated event")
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

// routeAvoidingCompleter churns (returns a placeholder from churnRoute) until that route
// appears in the request's AvoidRoutes, then returns a substantive answer — modelling a
// primary route that makes no progress and a healthy fallback route. F-A5 harness.
type routeAvoidingCompleter struct {
	churnProvider, churnModel string
	fallback                  *llm.Response
	sawAvoid                  bool
}

func (m *routeAvoidingCompleter) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	for _, r := range req.AvoidRoutes {
		if strings.Contains(r, m.churnProvider) {
			m.sawAvoid = true
			return m.fallback, nil
		}
	}
	return &llm.Response{Provider: m.churnProvider, Model: m.churnModel, Content: ""}, nil
}

// HasAlternateRoute models a router whose chain holds the churning route plus a
// healthy fallback.
func (m *routeAvoidingCompleter) HasAlternateRoute(_ *llm.Request, _ string) bool { return true }

func (m *routeAvoidingCompleter) Stream(_ context.Context, _ *llm.Request) (<-chan llm.StreamChunk, <-chan error) {
	ch := make(chan llm.StreamChunk)
	errs := make(chan error)
	close(ch)
	close(errs)
	return ch, errs
}

// F-A5: on same-route no-progress churn the loop must ADVANCE to a fallback route (via
// AvoidRoutes) and use its answer — not terminate on the churning route while a healthy
// fallback exists (recorded state: 16 prod churn turns, fallback_count~0, all degraded).
func TestLoop_AdvancesOffChurningRouteToFallback(t *testing.T) {
	mock := &routeAvoidingCompleter{
		churnProvider: "moonshot",
		churnModel:    "kimi-k2-turbo-preview",
		fallback:      &llm.Response{Provider: "deepseek", Model: "deepseek-chat", Content: "The capital of France is Paris."},
	}
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 2
	deps := LoopDeps{LLM: mock, Tools: NewToolRegistry(), Context: NewContextBuilder(DefaultContextConfig())}
	loop := NewLoop(cfg, deps)
	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("what is the capital of France?")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !mock.sawAvoid {
		t.Fatalf("loop never set AvoidRoutes for the churning route — it did not advance (done=%q)", loop.DoneReason())
	}
	if !strings.Contains(result, "Paris") {
		t.Fatalf("expected the fallback route's answer after advancing off churn, got %q (done=%q)", result, loop.DoneReason())
	}
}
