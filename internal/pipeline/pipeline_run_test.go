package pipeline

import (
	"context"
	"strconv"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// stubExecutor is a minimal ToolExecutor for pipeline tests.
// Returns a canned response without calling LLM, since these tests exercise
// pipeline orchestration (injection, shortcuts, guards) not inference.
type stubExecutor struct {
	response string
	// workProductTool, when set, simulates a subtask running a successful
	// work-product tool op (e.g. "write_file") before the assistant reply, so
	// tests can exercise the work-product completion gate.
	workProductTool string
}

func (s *stubExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	content := s.response
	if content == "" {
		content = "stub response"
	}
	if s.workProductTool != "" {
		session.AddToolResult("stub-call", s.workProductTool, `{"status":"ok"}`, false)
	}
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type failIfCalledExecutor struct {
	calls int
}

func (e *failIfCalledExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	session.AddAssistantMessage("executor should not have been called", nil)
	return "executor should not have been called", 1, nil
}

type sequencedExecutor struct {
	responses []string
	calls     int
}

func (s *sequencedExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	var content string
	if s.calls < len(s.responses) {
		content = s.responses[s.calls]
	}
	if content == "" {
		content = "stub response"
	}
	s.calls++
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type inspectionRootCaptureExecutor struct {
	rootsByCall [][]string
}

func (e *inspectionRootCaptureExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.rootsByCall = append(e.rootsByCall, session.InspectionTargetRoots())
	session.AddAssistantMessage("captured inspection root", nil)
	return "captured inspection root", 1, nil
}

type contentPartsCaptureExecutor struct {
	parts []llm.ContentPart
}

func (e *contentPartsCaptureExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	messages := session.Messages()
	if len(messages) > 0 {
		e.parts = append([]llm.ContentPart(nil), messages[len(messages)-1].ContentParts...)
	}
	session.AddAssistantMessage("captured multimodal parts", nil)
	return "captured multimodal parts", 1, nil
}

type destinationRootCaptureExecutor struct {
	rootsByCall []string
}

func (e *destinationRootCaptureExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.rootsByCall = append(e.rootsByCall, session.DestinationTargetRoot())
	content := "I will use the configured Obsidian vault destination root for the requested public dossier."
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type falseArtifactWriteSuccessExecutor struct {
	calls int
}

func (e *falseArtifactWriteSuccessExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	content := "The dossier has been successfully created and written to your Obsidian vault at Jonathan Machen - Public Dossier.md."
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type falseCapabilityDenialExecutor struct {
	calls int
}

func (e *falseCapabilityDenialExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	session.AddToolResult("repo-list", "list_directory", "ARCHITECTURE.md\narchitecture_rules.md\ndocs", false)
	content := "The architecture documentation was located, but because tools are now disabled, I can't directly read or compare its content with the code implementation."
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type deferralThenFalseCapabilityDenialExecutor struct {
	calls int
}

func (e *deferralThenFalseCapabilityDenialExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	session.SetTaskVerificationHints("conversation", "medium", "execute_directly", nil)
	session.AddToolResult("repo-list", "list_directory", "ARCHITECTURE.md\narchitecture_rules.md\ndocs", false)
	var content string
	switch e.calls {
	case 1:
		content = "I located the architecture documentation. Next steps: read those documents and compare them against the implementation."
	default:
		content = "Since my tools are currently disabled, please enable the necessary tools before I can continue."
	}
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type executionNoteCaptureExecutor struct {
	responses     []string
	toolResultsBy [][]ToolResultEntry
	notes         []string
	users         []string
	calls         int
}

func (e *executionNoteCaptureExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.notes = append(e.notes, session.TurnExecutionNote())
	for i := len(session.Messages()) - 1; i >= 0; i-- {
		if session.Messages()[i].Role == "user" {
			e.users = append(e.users, session.Messages()[i].Content)
			break
		}
	}
	var content string
	if e.calls < len(e.responses) {
		content = e.responses[e.calls]
	}
	if content == "" {
		content = "stub response"
	}
	if e.calls < len(e.toolResultsBy) {
		for i, tr := range e.toolResultsBy[e.calls] {
			session.AddToolResult("execution-note-capture-"+strconv.Itoa(e.calls)+"-"+strconv.Itoa(i), tr.ToolName, tr.Output, toolResultSignalsFailure(tr))
		}
	}
	e.calls++
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type memoryContextCaptureExecutor struct {
	memoryContexts []string
}

func (e *memoryContextCaptureExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.memoryContexts = append(e.memoryContexts, session.MemoryContext())
	session.AddAssistantMessage("The answer is 4.", nil)
	return "The answer is 4.", 1, nil
}

type routingTraceExecutor struct {
	model string
	trace *TraceRecorder
}

func (e *routingTraceExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	if e.trace != nil {
		e.trace.Annotate(TraceNSInference+".routing.winner", e.model)
		e.trace.Annotate(TraceNSInference+".routing.trace_source", "actual_request")
	}
	session.AddAssistantMessage("routed model response", nil)
	return "routed model response", 1, nil
}

type mismatchedArtifactRetryExecutor struct {
	calls int
}

func (e *mismatchedArtifactRetryExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	switch e.calls {
	case 1:
		proof := agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "goodbye", false)
		session.AddToolResultWithMetadata("call-1", "write_file", proof.Output(), proof.Metadata(), false)
		session.AddAssistantMessage("I wrote tmp/out.txt.", nil)
		return "I wrote tmp/out.txt.", 1, nil
	default:
		proof := agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "still wrong", false)
		session.AddToolResultWithMetadata("call-2", "write_file", proof.Output(), proof.Metadata(), false)
		session.AddAssistantMessage("I wrote tmp/out.txt containing exactly hello.", nil)
		return "I wrote tmp/out.txt containing exactly hello.", 1, nil
	}
}

type extraArtifactRetryExecutor struct {
	calls int
}

func (e *extraArtifactRetryExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	switch e.calls {
	case 1:
		alpha := agenttools.NewArtifactProof("workspace_file", "tmp/check/alpha.txt", "ALPHA", false)
		beta := agenttools.NewArtifactProof("workspace_file", "tmp/check/beta.txt", "BETA", false)
		session.AddToolResultWithMetadata("call-1", "write_file", alpha.Output(), alpha.Metadata(), false)
		session.AddToolResultWithMetadata("call-2", "write_file", beta.Output(), beta.Metadata(), false)
		session.AddAssistantMessage("I created alpha.txt, beta.txt, and gamma.txt.", nil)
		return "I created alpha.txt, beta.txt, and gamma.txt.", 1, nil
	default:
		session.AddAssistantMessage("I created alpha.txt, beta.txt, and gamma.txt.", nil)
		return "I created alpha.txt, beta.txt, and gamma.txt.", 1, nil
	}
}

type unexpectedArtifactWriteRetryExecutor struct {
	calls int
}

func (e *unexpectedArtifactWriteRetryExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	switch e.calls {
	case 1:
		alpha := agenttools.NewArtifactProof("workspace_file", "tmp/check/alpha.txt", "ALPHA", false)
		beta := agenttools.NewArtifactProof("workspace_file", "tmp/check/beta.txt", "BETA", false)
		gamma := agenttools.NewArtifactProof("workspace_file", "tmp/check/gamma.txt", "GAMMA", false)
		session.AddToolResultWithMetadata("call-1", "write_file", alpha.Output(), alpha.Metadata(), false)
		session.AddToolResultWithMetadata("call-2", "write_file", beta.Output(), beta.Metadata(), false)
		session.AddToolResultWithMetadata("call-3", "write_file", gamma.Output(), gamma.Metadata(), false)
		session.AddAssistantMessage("I created alpha.txt, beta.txt, and gamma.txt.", nil)
		return "I created alpha.txt, beta.txt, and gamma.txt.", 1, nil
	default:
		session.AddAssistantMessage("I created alpha.txt, beta.txt, and gamma.txt.", nil)
		return "I created alpha.txt, beta.txt, and gamma.txt.", 1, nil
	}
}

type emptyVerifierRetryExecutor struct {
	calls int
}

func (e *emptyVerifierRetryExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	var content string
	if e.calls == 1 {
		content = "The root cause was a stale cache entry in billing."
	}
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

type reflectFinalizationExecutor struct {
	calls int
}

func (e *reflectFinalizationExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	proof := agenttools.NewInspectionProof("file_glob", "glob_files", ".", 1).WithPattern("*.yml")
	session.AddToolResultWithMetadata("call-1", "glob_files", "tmp/config.yml", proof.Metadata(), false)
	content := "The active model settings are configured in tmp/config.yml."
	session.AddAssistantMessageWithPhase(content, nil, "reflect")
	return content, 1, nil
}

type emptyAfterToolProgressExecutor struct{}

func (e *emptyAfterToolProgressExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	session.AddToolResult("call-1", "get_runtime_context", "runtime context captured", false)
	return "", 1, nil
}

type emptyFinalExecutor struct{}

func (e *emptyFinalExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	session.AddAssistantMessage("", nil)
	return "", 1, nil
}

type countOnlyRawListingExecutor struct{}

func (e *countOnlyRawListingExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	proof := agenttools.NewInspectionProof("file_glob", "glob_files", ".", 3).WithPattern("**/*.md")
	raw := "README.md\ndocs/architecture-gap-report.md\ndocs/regression-test-matrix.md"
	session.AddToolResultWithMetadata("call-1", "glob_files", raw, proof.Metadata(), false)
	session.AddAssistantMessage(raw, nil)
	return raw, 1, nil
}

type countOnlyExactToolResultExecutor struct{}

func (e *countOnlyExactToolResultExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	bounded := agenttools.NewInspectionProof("file_glob", "glob_files", ".", 50).WithPattern("**/*.md")
	session.AddToolResultWithMetadata("call-1", "glob_files", "matched at least 50 files; showing first 50 due to limit", bounded.Metadata(), false)
	session.AddToolResult("call-2", "run_command", "97\n97", false)
	content := "At least 50."
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

// stubRetriever is a minimal MemoryRetriever for pipeline tests.
type stubRetriever struct {
	result string
	active string
}

func (s *stubRetriever) Retrieve(_ context.Context, _, _ string, _ int) string {
	return s.result
}

func (s *stubRetriever) RetrieveActiveContext(_ context.Context, _ string, _ int) string {
	return s.active
}

func TestStageMemoryRetrieval_AllowRetrievalFalseSuppressesMemoryHandles(t *testing.T) {
	pipe := New(PipelineDeps{Retriever: &stubRetriever{
		result: "[Retrieved Evidence]\n- stale prior failure",
		active: "[Working State]\n- stale active note",
	}})
	sess := NewSession("sess-no-retrieval", "agent-1", "Test")
	pc := &pipelineContext{
		session: sess,
		content: "tell me about the tools you can use, pick one at random, and use it",
		tr:      NewTraceRecorder(),
		synthesis: TaskSynthesis{
			Intent:          "question",
			Complexity:      "simple",
			RetrievalNeeded: true,
		},
		policy: TurnEnvelopePolicy{
			ToolProfile:    ToolProfileFocusedToolDemonstration,
			AllowRetrieval: false,
		},
	}

	pipe.stageMemoryRetrieval(context.Background(), pc)

	if got := sess.MemoryIndex(); got != "" {
		t.Fatalf("memory index = %q, want empty when AllowRetrieval=false", got)
	}
	if got := sess.MemoryContext(); got != "" {
		t.Fatalf("memory context = %q, want empty when AllowRetrieval=false", got)
	}
}

func TestStageToolExecutionNote_FocusedToolDemonstration(t *testing.T) {
	pipe := New(PipelineDeps{})
	pipe.pruner = &countingPolicyPruner{
		fn: func(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
		},
	}
	sess := NewSession("sess-tool-demo-note", "agent-1", "Test")
	pc := &pipelineContext{
		session: sess,
		tr:      NewTraceRecorder(),
		policy: TurnEnvelopePolicy{
			ToolProfile:    ToolProfileFocusedToolDemonstration,
			MaxTools:       4,
			AllowRetrieval: false,
		},
	}

	pipe.stageToolPruning(context.Background(), pc)

	note := sess.TurnExecutionNote()
	if !strings.Contains(note, "focused tool-demonstration turn") {
		t.Fatalf("turn execution note = %q", note)
	}
	if !strings.Contains(note, "observed result") {
		t.Fatalf("turn execution note should bind finalization to observed results, got %q", note)
	}
}

func TestStageToolExecutionNote_FocusedWebReadRequiresLiveEvidenceOrBlocker(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := NewSession("sess-web-note", "agent-1", "Test")
	pc := &pipelineContext{
		session: sess,
		content: "What is the weather in Mayran, Switzerland right now?",
		tr:      NewTraceRecorder(),
		policy: TurnEnvelopePolicy{
			ToolProfile:    ToolProfileFocusedWebRead,
			MaxTools:       6,
			AllowRetrieval: false,
		},
	}

	pipe.stageToolExecutionNote(pc)

	note := sess.TurnExecutionNote()
	for _, want := range []string{
		"live public web evidence",
		"no web-read tool is selected",
		"cannot verify current external information",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("turn execution note missing %q: %q", want, note)
		}
	}
}

func TestStageToolExecutionNote_FocusedWebReadDirectsSelectedWebToolUse(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := NewSession("sess-web-tool-note", "agent-1", "Test")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}}})
	pc := &pipelineContext{
		session: sess,
		content: "What is the weather in Mayran, Switzerland right now?",
		tr:      NewTraceRecorder(),
		policy: TurnEnvelopePolicy{
			ToolProfile:    ToolProfileFocusedWebRead,
			MaxTools:       6,
			AllowRetrieval: false,
		},
	}

	pipe.stageToolExecutionNote(pc)

	note := sess.TurnExecutionNote()
	for _, want := range []string{
		"prefer direct source/API fetches",
		"CAPTCHA/search-shell pages as failures",
		"observed source values",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("turn execution note missing %q: %q", want, note)
		}
	}
}

func TestStageToolExecutionNote_FocusedMemoryActionDirectsEvidenceUse(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := NewSession("sess-memory-action-note", "agent-1", "Test")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
	})
	pc := &pipelineContext{
		session: sess,
		content: "Review your memories and see if there is some proactive action you can take without requiring substantial input from me.",
		tr:      NewTraceRecorder(),
		policy: TurnEnvelopePolicy{
			ToolProfile:    ToolProfileFocusedMemoryAction,
			MaxTools:       8,
			AllowRetrieval: true,
		},
	}

	pipe.stageToolExecutionNote(pc)

	note := sess.TurnExecutionNote()
	for _, want := range []string{
		"memory-backed proactive-action",
		"call one selected memory, runtime, or task-inspection tool",
		"or finalize by listing possible tools",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("turn execution note missing %q: %q", want, note)
		}
	}
}
