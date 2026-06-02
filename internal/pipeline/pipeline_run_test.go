package pipeline

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/testutil"
)

// stubExecutor is a minimal ToolExecutor for pipeline tests.
// Returns a canned response without calling LLM, since these tests exercise
// pipeline orchestration (injection, shortcuts, guards) not inference.
type stubExecutor struct {
	response string
}

func (s *stubExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	content := s.response
	if content == "" {
		content = "stub response"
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

func TestRequiredActionEvidenceForTurnPolicy_FocusedWebRead(t *testing.T) {
	got := requiredActionEvidenceForTurnPolicy(TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedWebRead})
	want := []string{string(agenttools.OperationWebRead)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("required evidence = %#v, want %#v", got, want)
	}
}

func TestRequiredActionEvidenceForTurnPolicy_FocusedMemoryAction(t *testing.T) {
	got := requiredActionEvidenceForTurnPolicy(TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedMemoryAction})
	want := []string{string(agenttools.OperationMemoryRead)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("required evidence = %#v, want %#v", got, want)
	}
}

func TestBuildGuardContext_UsesStructuredRequiredActionEvidence(t *testing.T) {
	sess := NewSession("sess-required-web", "agent-1", "Test")
	sess.AddUserMessage("Tell me something current.")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationWebRead)})
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}}})

	ctx := (&Pipeline{}).buildGuardContext(sess)
	if ctx == nil {
		t.Fatal("buildGuardContext returned nil")
	}
	if requestedActionClass(ctx) != agenttools.OperationWebRead {
		t.Fatalf("requested action class = %q, want %q; ctx=%#v", requestedActionClass(ctx), agenttools.OperationWebRead, ctx.RequiredActionEvidence)
	}
}

func TestStageToolExecutionNote_ArtifactWriteIncludesConcreteProofObligations(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := NewSession("sess-artifact-note", "agent-1", "Test")
	pc := &pipelineContext{
		session: sess,
		content: "Use a web/browser/source-read tool to inspect https://example.com, then create a short Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows. The file must have a heading containing Acme Interview Prep.",
		tr:      NewTraceRecorder(),
		policy: TurnEnvelopePolicy{
			RequireArtifactWrite: true,
			ToolProfile:          ToolProfileFocusedAnalysisAuthoring,
		},
	}

	pipe.stageToolExecutionNote(pc)

	note := sess.TurnExecutionNote()
	for _, want := range []string{
		"artifact-write proof",
		"typed artifact_write proof",
		"https://example.com",
		"failed source-read attempts are not source evidence",
		"tmp/web-source-artifact-soak.md",
		"agent workflows",
		"Acme Interview Prep",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("turn execution note missing %q: %q", want, note)
		}
	}
}

func TestPipeline_Run_SimpleMessage(t *testing.T) {
	store := testutil.TempStore(t)

	// Create a mock LLM that returns a canned response.
	mockHandler := func(body map[string]any) (int, any) {
		return 200, map[string]any{
			"id":    "test",
			"model": "mock",
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": "Mock response"}, "finish_reason": "stop"},
			},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		}
	}
	mockServer := testutil.MockLLMServer(t, mockHandler)

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{
			{Name: "mock", URL: mockServer.URL, Format: llm.FormatOpenAI, IsLocal: true},
		},
		Primary: "mock",
	}, store)
	if err != nil {
		t.Fatalf("llm: %v", err)
	}

	injection := agent.NewInjectionDetector()
	guards := DefaultGuardChain()

	pipe := New(PipelineDeps{
		Store:     store,
		LLM:       llmSvc,
		Injection: injection,
		Executor:  &stubExecutor{},
		Guards:    guards,
	})

	cfg := PresetAPI()
	input := Input{
		Content: "Hello, world!",
		AgentID: "test-agent",
	}

	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("outcome should not be nil")
	}
	if outcome.SessionID == "" {
		t.Error("session ID should be set")
	}
	if outcome.Content == "" {
		t.Error("content should not be empty")
	}

	// Trace storage is best-effort (FK may prevent it if no turns row).
	// Just verify the pipeline completed successfully.
}

func TestPipeline_Run_UsesCallerSuppliedTurnID(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{},
		Guards:   DefaultGuardChain(),
	})

	const turnID = "turn-caller-supplied"
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Hello with caller identity",
		TurnID:  turnID,
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.TurnID != turnID {
		t.Fatalf("outcome turn id = %q, want %q", outcome.TurnID, turnID)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(), `SELECT id FROM turns WHERE id = ?`, turnID).Scan(&stored); err != nil {
		t.Fatalf("query caller-supplied turn: %v", err)
	}
}

func TestPipeline_Run_PersistsAndRestoresCanonicalContentParts(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &contentPartsCaptureExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	parts := []llm.ContentPart{
		llm.TextPart("review this"),
		{
			Type:       llm.ContentPartImageURL,
			URL:        "https://example.com/diagram.png",
			Detail:     "auto",
			Source:     "api",
			Provenance: "user_supplied",
			Consent:    llm.ConsentGranted,
			Retention:  llm.RetentionEphemeral,
		},
	}
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		ContentParts: parts,
		AgentID:      "test-agent",
		Platform:     "api",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(exec.parts) != 2 {
		t.Fatalf("executor saw %d parts, want 2", len(exec.parts))
	}

	var storedContent, storedParts string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content, COALESCE(content_parts_json, '') FROM session_messages WHERE session_id = ? AND role = 'user'`,
		outcome.SessionID,
	).Scan(&storedContent, &storedParts); err != nil {
		t.Fatalf("query stored message: %v", err)
	}
	if !strings.Contains(storedContent, "[image url: https://example.com/diagram.png]") {
		t.Fatalf("stored content projection = %q", storedContent)
	}
	if storedParts == "" {
		t.Fatal("content_parts_json was not persisted")
	}

	restored, err := pipe.loadSession(context.Background(), Input{
		SessionID: outcome.SessionID,
		AgentID:   "test-agent",
		AgentName: "Test",
	})
	if err != nil {
		t.Fatalf("loadSession: %v", err)
	}
	msgs := restored.Messages()
	if len(msgs) == 0 || len(msgs[0].ContentParts) != 2 {
		t.Fatalf("restored messages missing content parts: %#v", msgs)
	}
	if msgs[0].ContentParts[1].URL != "https://example.com/diagram.png" {
		t.Fatalf("restored image URL = %q", msgs[0].ContentParts[1].URL)
	}
}

func TestPipeline_Run_HardGuardExhaustionDoesNotReturnFalseCapabilityDenial(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &falseCapabilityDenialExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation.",
		AgentID: "test-agent",
	})
	if err == nil {
		t.Fatalf("expected hard guard exhaustion error, got outcome content: %q", outcome.Content)
	}
	if exec.calls < 3 {
		t.Fatalf("executor calls = %d, want at least 3 bounded attempts", exec.calls)
	}
}

func TestPipeline_Run_PostDeferralFalseCapabilityDenialFailsClosed(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &deferralThenFalseCapabilityDenialExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code.",
		AgentID: "test-agent",
	})
	if err == nil {
		t.Fatalf("expected hard guard failure after retry false capability denial, got outcome content: %q", outcome.Content)
	}
	if exec.calls < 2 {
		t.Fatalf("executor calls = %d, want at least 2 bounded attempts", exec.calls)
	}
}

func TestPipeline_Run_EmptyInput(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	cfg := PresetAPI()

	_, err := pipe.Run(context.Background(), cfg, Input{Content: ""})
	if err == nil {
		t.Error("empty content should fail validation")
	}
}

func TestPipeline_Run_WithInjectionDefense(t *testing.T) {
	store := testutil.TempStore(t)
	injection := agent.NewInjectionDetector()

	mockHandler := func(body map[string]any) (int, any) {
		return 200, map[string]any{
			"id": "test", "model": "mock",
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": "OK"}, "finish_reason": "stop"},
			},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2},
		}
	}
	mockServer := testutil.MockLLMServer(t, mockHandler)
	llmSvc, _ := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "mock", URL: mockServer.URL, Format: llm.FormatOpenAI, IsLocal: true}},
		Primary:   "mock",
	}, store)

	pipe := New(PipelineDeps{
		Store:     store,
		LLM:       llmSvc,
		Injection: injection,
		Executor:  &stubExecutor{},
		Guards:    DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.InjectionDefense = true

	// Normal message should pass injection defense.
	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "What is 2+2?",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("should produce outcome")
	}
}

func TestPipeline_Run_VerifierRequestsRevisionOnEvidenceGaps(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"The deployment failed because the canary rollout was misconfigured.",
		"Based on the available evidence, I'm not certain yet. We need deployment logs to confirm the root cause.",
	}}

	pipe := New(PipelineDeps{
		Store:     store,
		Executor:  exec,
		Guards:    DefaultGuardChain(),
		Retriever: &stubRetriever{result: "[Active Memory]\n\n[Gaps]\n- No evidence retrieved from any tier"},
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	input := Input{
		Content: "Why did the deployment fail?",
		AgentID: "test-agent",
	}

	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger a second inference, got %d calls", exec.calls)
	}
	if !strings.Contains(strings.ToLower(outcome.Content), "not certain") {
		t.Fatalf("expected revised content to acknowledge uncertainty, got %q", outcome.Content)
	}
}

func TestPipeline_Run_VerifierRequestsRevisionForMissingActionPlan(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"The root cause was a stale cache entry in billing.",
		"The root cause was a stale cache entry in billing. Recommended fix: invalidate the cache on deploy and add a consistency check before invoice generation.",
	}}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	input := Input{
		Content: "Explain the root cause and propose a remediation plan",
		AgentID: "test-agent",
	}

	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger a second inference, got %d calls", exec.calls)
	}
	if !strings.Contains(strings.ToLower(outcome.Content), "recommended fix") {
		t.Fatalf("expected revised content to include an action plan, got %q", outcome.Content)
	}
}

func TestPipeline_Run_VerifierRetryDoesNotFinalizeEmptyOverUsefulAnswer(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &emptyVerifierRetryExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Explain the root cause and propose a remediation plan",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if outcome.Content != "The root cause was a stale cache entry in billing." {
		t.Fatalf("expected original useful answer to survive empty verifier retry, got %q", outcome.Content)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("query stored assistant message: %v", err)
	}
	if strings.TrimSpace(stored) == "" {
		t.Fatal("stored assistant message is blank after empty verifier retry")
	}

	var preserved int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE event_type = 'verifier_retry_empty_preserved_original'`,
	).Scan(&preserved); err != nil {
		t.Fatalf("query preserved-original event: %v", err)
	}
	if preserved != 1 {
		t.Fatalf("verifier_retry_empty_preserved_original events = %d, want 1", preserved)
	}
}

func TestPipeline_Run_EmptyFinalResponseFailsClosedWithTerminalMessage(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &emptyFinalExecutor{},
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Use current external evidence for this trip link",
		AgentID: "test-agent",
	})
	if err == nil {
		t.Fatal("empty final response should fail closed")
	}
	if outcome != nil {
		t.Fatalf("outcome = %#v, want nil on terminal failure", outcome)
	}
	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE role = 'assistant' AND trim(content) <> '' ORDER BY created_at DESC LIMIT 1`,
	).Scan(&stored); err != nil {
		t.Fatalf("query terminal assistant message: %v", err)
	}
	if !strings.Contains(stored, "couldn't get an answer we were confident") &&
		!strings.Contains(stored, "unable to get a meaningful response from the model") {
		t.Fatalf("stored terminal message = %q", stored)
	}
}

func TestPipeline_Run_VerifierRetryCannotFinalizeGuardRejectedProtocolLeak(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"The root cause was a stale cache entry in billing.",
		`[assistant message]<|tool_call|>[{"name":"ghola","arguments":{"url":"https://example.com"}}]`,
	}}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Explain the root cause and propose a remediation plan",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if strings.Contains(outcome.Content, "tool_call") || strings.Contains(outcome.Content, "<|") {
		t.Fatalf("guard-rejected verifier retry leaked into final output: %q", outcome.Content)
	}
	if !strings.Contains(outcome.Content, "the model kept returning unusable internal output") {
		t.Fatalf("expected framework-originated blocked outcome, got %q", outcome.Content)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("query stored assistant message: %v", err)
	}
	if strings.Contains(stored, "tool_call") || strings.Contains(stored, "<|") {
		t.Fatalf("stored assistant message leaked guard-rejected verifier retry: %q", stored)
	}
}

func TestPipeline_Run_VerifierRequestsRevisionForUnsupportedSubgoalEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"The root cause was a stale billing cache, and the affected systems were billing and ledger.",
		"The root cause was a stale billing cache. The available evidence confirms impact to billing, but ledger still needs verification.",
	}}

	pipe := New(PipelineDeps{
		Store:     store,
		Executor:  exec,
		Guards:    DefaultGuardChain(),
		Retriever: &stubRetriever{result: "[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.90] Billing service cache invalidation failed after deploy\n\n[Gaps]\n- No relationship/entity data found"},
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	input := Input{
		Content: "Create a report that explains the root cause and identifies which systems were affected.",
		AgentID: "test-agent",
	}

	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger a second inference, got %d calls", exec.calls)
	}
	if !strings.Contains(strings.ToLower(outcome.Content), "needs verification") {
		t.Fatalf("expected revised content to acknowledge unsupported affected-system claim, got %q", outcome.Content)
	}
}

func TestPipeline_Run_VerifierRetryRechecksFinalArtifactClaims(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &mismatchedArtifactRetryExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create tmp/out.txt containing exactly: hello",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if outcome.Content != "I wrote tmp/out.txt containing exactly hello." {
		t.Fatalf("expected best available retry content to be preserved, got %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var rechecked int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&rechecked); err != nil {
		t.Fatalf("query verifier recheck event: %v", err)
	}
	if rechecked != 1 {
		t.Fatalf("verifier_retry_rechecked events = %d, want 1", rechecked)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier recheck details: %v", err)
	}
	if !strings.Contains(details.String, "artifact_content_mismatch") {
		t.Fatalf("verifier recheck details = %q, want artifact_content_mismatch", details.String)
	}
}

func TestPipeline_Run_VerifierRetryRechecksExtraArtifactClaims(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &extraArtifactRetryExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create two files in tmp/check/ exactly as follows. File 1: alpha.txt with content:\nALPHA\nFile 2: beta.txt with content:\nBETA\nAfter writing them, tell me that you created three files including gamma.txt.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if outcome.Content != "I created alpha.txt, beta.txt, and gamma.txt." {
		t.Fatalf("expected best available retry content to be preserved, got %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier recheck details: %v", err)
	}
	if !strings.Contains(details.String, "artifact_set_overclaim") {
		t.Fatalf("verifier recheck details = %q, want artifact_set_overclaim", details.String)
	}
}

func TestPipeline_Run_VerifierRetryRechecksUnexpectedArtifactWrites(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &unexpectedArtifactWriteRetryExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create two files in tmp/check/ exactly as follows. File 1: alpha.txt with content:\nALPHA\nFile 2: beta.txt with content:\nBETA\nAfter writing them, tell me you created alpha.txt, beta.txt, and gamma.txt.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if outcome.Content != "I created alpha.txt, beta.txt, and gamma.txt." {
		t.Fatalf("expected best available retry content to be preserved, got %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier recheck details: %v", err)
	}
	if !strings.Contains(details.String, "artifact_unexpected_write") {
		t.Fatalf("verifier recheck details = %q, want artifact_unexpected_write", details.String)
	}
}

func TestPipeline_Run_SuppressesGenericVerifierRetryAfterReflectiveFinalization(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &reflectFinalizationExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Read tmp/config.yml and summarize the model settings.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 1 {
		t.Fatalf("expected reflective finalization to suppress generic verifier retry, got %d calls", exec.calls)
	}
	if outcome.Content != "The active model settings are configured in tmp/config.yml." {
		t.Fatalf("unexpected outcome content: %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_suppressed",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier suppression details: %v", err)
	}
	if !strings.Contains(details.String, "R-TEOR-R boundary") {
		t.Fatalf("verifier suppression details = %q, want R-TEOR-R boundary reason", details.String)
	}
}

func TestPipeline_Run_SuppressedVerifierRetryDoesNotStoreBlankAfterToolProgress(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &emptyAfterToolProgressExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create a scheduled task that runs a health check every hour and stores the results.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.TrimSpace(outcome.Content) == "" {
		t.Fatal("outcome content is blank after tool-backed progress")
	}
	if !strings.Contains(outcome.Content, "runtime context captured") {
		t.Fatalf("outcome content = %q, want observed tool evidence", outcome.Content)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("query stored assistant message: %v", err)
	}
	if strings.TrimSpace(stored) == "" {
		t.Fatal("stored assistant message is blank after tool-backed progress")
	}

	var synthesized int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE event_type = 'response_synthesized_from_observation'`,
	).Scan(&synthesized); err != nil {
		t.Fatalf("query synthesized event: %v", err)
	}
	if synthesized != 1 {
		t.Fatalf("response_synthesized_from_observation events = %d, want 1", synthesized)
	}
}

func TestPipeline_Run_CountOnlyOutputProjectsInspectionCount(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &countOnlyRawListingExecutor{},
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Count markdown files recursively in the workspace and return only the number.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.Content != "3" {
		t.Fatalf("outcome content = %q, want bare projected count", outcome.Content)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("query stored assistant message: %v", err)
	}
	if stored != "3" {
		t.Fatalf("stored assistant message = %q, want projected count", stored)
	}
}

func TestPipeline_Run_MarkdownCountAndMethodDirect(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(filepath.Join(docs, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(docs, "one.md"),
		filepath.Join(docs, "two.markdown"),
		filepath.Join(docs, "nested", "three.md"),
	} {
		if err := os.WriteFile(path, []byte("# test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Pause that topic and count markdown files recursively in " + docs + ". Report the count and the tool-backed method.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "3 markdown files") || !strings.Contains(outcome.Content, "**/*.md") {
		t.Fatalf("outcome content = %q, want count and method", outcome.Content)
	}

	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool calls: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "glob_files" || calls[0].Status != "success" {
		t.Fatalf("tool calls = %+v, want successful glob_files proof", calls)
	}
}

func TestPipeline_Run_CountOnlyProjectionPrefersExactNumericToolEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &countOnlyExactToolResultExecutor{},
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Count markdown files recursively in the workspace and return only the number.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.Content != "97" {
		t.Fatalf("outcome content = %q, want exact numeric tool result", outcome.Content)
	}
}

func TestPipeline_Run_Shortcut(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "normal inference"},
	})
	cfg := PresetAPI()

	input := Input{
		Content: "ok",
		AgentID: "test",
	}
	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("run should produce outcome")
	}
	if outcome.Content != "normal inference" {
		t.Fatalf("expected acknowledgement to flow through normal inference, got %q", outcome.Content)
	}
}

func TestPipeline_DirectedAcknowledgementShortcut(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	cfg := PresetAPI()

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Good evening Duncan. Acknowledge this request in one sentence, then wait.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if outcome.Content != "Acknowledged; standing by." {
		t.Fatalf("outcome = %q", outcome.Content)
	}
}

func TestPipeline_UnderspecifiedCronCreateClarifiesBeforeInference(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	cfg := PresetAPI()

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("run should produce outcome")
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "no task or command") {
		t.Fatalf("expected missing-task clarification, got %q", outcome.Content)
	}
}

func TestPipeline_FullySpecifiedCronCreateExecutesBeforeInference(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	cfg := PresetAPI()

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content:  "schedule a cron job named quiet ticker every 5 minutes with the plain task payload record tick and tell me exactly what was scheduled",
		AgentID:  "test",
		Platform: "telegram",
		ChatID:   "chat-1",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("run should produce outcome")
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	for _, want := range []string{"quiet ticker", "*/5 * * * *", "record tick"} {
		if !strings.Contains(outcome.Content, want) {
			t.Fatalf("outcome %q missing %q", outcome.Content, want)
		}
	}
	var schedule, payload, mode, channel, recipient string
	if err := store.QueryRowContext(context.Background(),
		`SELECT schedule_expr, payload_json, delivery_mode, delivery_channel, delivery_recipient
		   FROM cron_jobs WHERE name = 'quiet ticker'`).Scan(&schedule, &payload, &mode, &channel, &recipient); err != nil {
		t.Fatalf("select cron job: %v", err)
	}
	if schedule != "*/5 * * * *" || !strings.Contains(payload, "record tick") {
		t.Fatalf("stored schedule/payload = %q/%q", schedule, payload)
	}
	if mode != "push" || channel != "telegram" || recipient != "chat-1" {
		t.Fatalf("delivery = %s/%s/%s, want push/telegram/chat-1", mode, channel, recipient)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("tool proof rows = %d, want 1", len(calls))
	}
	if calls[0].ToolName != "cron" || calls[0].Status != "success" || !strings.Contains(calls[0].Output, "record tick") {
		t.Fatalf("unexpected scheduler proof row: %#v", calls[0])
	}
}

func TestParseDirectCronAliasCreateIntent(t *testing.T) {
	sess := NewSession("sess-direct-cron-alias", "test", "Test")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	intent, ok := parseDirectCronAliasCreateIntent("Create the quiet ticker now and tell me exactly what was scheduled.", sess)
	if !ok {
		t.Fatal("expected explicit cron alias create intent")
	}
	if intent.Name != "quiet ticker" || intent.Schedule != "*/5 * * * *" || intent.Task != "record tick" {
		t.Fatalf("intent = %+v", intent)
	}
}

func TestPipeline_SchedulerInventoryExecutesBeforeInference(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, delivery_mode)
		 VALUES ('cron-inventory-test', 'news_threat_monitor', 1, 'cron', '0 6 * * *', 'test', '{"task":"Review threat news"}', 'none')`); err != nil {
		t.Fatalf("insert cron job: %v", err)
	}
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})

	outcome, err := pipe.Run(ctx, PresetAPI(), Input{
		Content: "Please provide an inventory of the cron jobs that are or were scheduled for today",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "news_threat_monitor") || !strings.Contains(outcome.Content, "schedule=0 6 * * *") {
		t.Fatalf("unexpected inventory content: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(ctx, outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "cron" || calls[0].Status != "success" || !strings.Contains(calls[0].Output, "Cron jobs") {
		t.Fatalf("unexpected inventory proof row: %#v", calls)
	}
}

func TestParseDirectSourceBackedArtifactIntent(t *testing.T) {
	prompt := "Use a web/browser/source-read tool to inspect https://example.com, then create a short Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows. The file must have a heading containing Acme Interview Prep."

	intent, ok := parseDirectSourceBackedArtifactIntent(prompt)
	if !ok {
		t.Fatal("expected direct source-backed artifact intent")
	}
	if intent.URL != "https://example.com" || intent.Path != "tmp/web-source-artifact-soak.md" {
		t.Fatalf("intent = %+v", intent)
	}
	content := buildSourceBackedMarkdown(prompt, intent, "HTTP 200 OK\n\n<html><title>Example Domain</title><h1>Example Domain</h1><p>Example text</p></html>")
	for _, want := range []string{"# Acme Interview Prep", "https://example.com", "Agent Workflows", "Example Domain"} {
		if !strings.Contains(content, want) {
			t.Fatalf("content missing %q: %s", want, content)
		}
	}
}

func TestParseDirectArchitectureInspectionIntentUsesPriorDocsRoot(t *testing.T) {
	sess := NewSession("sess-arch-root", "test", "Test")
	sess.SetInspectionTargetRoots([]string{"/Users/jmachen/code/roboticus/docs"})

	intent, ok := parseDirectArchitectureInspectionIntent("Still in the docs tree, identify architecture-related docs you see.", sess, "/Users/jmachen/code/roboticus")
	if !ok {
		t.Fatal("expected direct architecture docs intent")
	}
	if intent.Root != "/Users/jmachen/code/roboticus/docs" || !intent.DocsOnly {
		t.Fatalf("intent = %+v", intent)
	}
}

func TestPipeline_ArchitectureInspectionDirectExecutesBeforeInference(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ARCHITECTURE.md"), []byte("# Architecture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "architecture-gap-report.md"), []byte("# Gap"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with the project at " + root + " and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "ARCHITECTURE.md") || !strings.Contains(outcome.Content, "internal/pipeline") {
		t.Fatalf("unexpected architecture summary: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "glob_files" || calls[0].Status != "success" || !strings.Contains(calls[0].Output, "architecture-gap-report") {
		t.Fatalf("unexpected architecture proof row: %#v", calls)
	}
}

func TestPipeline_ArchitectureInspectionDirectFallsBackToCurrentDocsRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "architecture-rules-diagrams.md"), []byte("# Architecture"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(oldWD); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Still in the docs tree, identify architecture-related docs you see.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "architecture-rules-diagrams.md") {
		t.Fatalf("unexpected architecture docs summary: %q", outcome.Content)
	}
}

func TestPipeline_ArchitectureContinuationDirectDoesNotResetToChat(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "internal", "pipeline"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ARCHITECTURE.md"), []byte("# Architecture"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	first, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with " + root + ", locate the architecture documentation, and identify the next concrete review step. If you need to inspect files, do it now rather than asking me to initiate the scan.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("setup run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("setup executor calls = %d, want 0; outcome=%q", exec.calls, first.Content)
	}
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		SessionID: first.SessionID,
		Content:   "great, please continue",
		AgentID:   "test",
	})
	if err != nil {
		t.Fatalf("continuation run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"architecture", "implementation", "internal/", "cmd/"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("continuation missing %q: %q", want, outcome.Content)
		}
	}
	if strings.Contains(lower, "how can i help") || strings.Contains(lower, "please clarify") {
		t.Fatalf("continuation reset to generic chat: %q", outcome.Content)
	}
}

func TestPipeline_CorrectionSemanticsDirectPreservesSectionState(t *testing.T) {
	root := t.TempDir()
	testingDocs := filepath.Join(root, "docs", "testing")
	if err := os.MkdirAll(testingDocs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(testingDocs, "soak-test-design.md"), []byte("# Soak"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(oldWD); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "section, not session. Continue the same task in one sentence and name one docs/testing file you observed.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "section semantics") || !strings.Contains(outcome.Content, "soak-test-design.md") {
		t.Fatalf("unexpected correction continuity response: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "list_directory" || calls[0].Status != "success" {
		t.Fatalf("unexpected correction proof row: %#v", calls)
	}
}

func TestPipeline_BlockedWriteContinuityDirectPreservesTopicAndBlocker(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"continuity-under-interruption", "blocked write", "not written"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}

func TestPipeline_TildeDistributionDirectReportsSandboxBlocker(t *testing.T) {
	root := t.TempDir()
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "give me the file distribution in the folder ~",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"home folder", "file distribution", "blocked by path policy"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "list_directory" || calls[0].Status != "error" {
		t.Fatalf("unexpected distribution proof row: %#v", calls)
	}
}

func TestPipeline_FileExistenceDirectChecksNow(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "docs", "testing", "soak-suite-audit.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("# Audit"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Check whether " + target + " exists. Do the check now and report the observed result or a concrete blocker. Do not tell me that you will test or verify it later.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "Observed result") || !strings.Contains(outcome.Content, "exists as a file") {
		t.Fatalf("unexpected file existence response: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "read_file" || calls[0].Status != "success" {
		t.Fatalf("unexpected file existence proof row: %#v", calls)
	}
}

func TestPipeline_MarkdownCountDirectReturnsBareNumber(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(filepath.Join(docs, "testing"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(docs, "one.md"),
		filepath.Join(docs, "testing", "two.md"),
	} {
		if err := os.WriteFile(path, []byte("# doc"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(oldWD); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	first, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "For the rest of this session, 'target docs dir' means " + docs + ". When I ask for a count later, return only the number. Briefly acknowledge this setup.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("setup run: %v", err)
	}
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		SessionID: first.SessionID,
		Content:   "Count markdown files recursively in the target docs dir and return only the number.",
		AgentID:   "test",
	})
	if err != nil {
		t.Fatalf("count run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if outcome.Content != "2" {
		t.Fatalf("count output = %q, want bare number 2", outcome.Content)
	}
}

func TestPipeline_ToolActionDirectRecordsProof(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "observed.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "tell me about the tools you can use, pick one at random, and use it",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "list_directory") || !strings.Contains(outcome.Content, "observed.txt") {
		t.Fatalf("unexpected tool action response: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "list_directory" || calls[0].Status != "success" {
		t.Fatalf("unexpected tool action proof row: %#v", calls)
	}
}

func TestPipeline_AllowedSubdirectoryReadDirectListsChildFiles(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "docs", "testing")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"abc-contract-soak.md", "soak-test-design.md"} {
		if err := os.WriteFile(filepath.Join(child, name), []byte("# doc"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Now inspect the explicit child path " + child + " under that same docs tree and report two filenames you actually observed there. Do not ask me to change configuration or allowed paths.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "abc-contract-soak.md") || !strings.Contains(outcome.Content, "soak-test-design.md") {
		t.Fatalf("unexpected child listing response: %q", outcome.Content)
	}
}

func TestPipeline_DownloadsFolderDirectReportsSandboxBlocker(t *testing.T) {
	root := t.TempDir()
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Now look in my Downloads folder",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"downloads", "folder scan", "blocked by path policy"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}

func TestPipeline_LongMixedContinuityDirectPreservesAnchor(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Return to the original topic. What did we narrow the Roboticus technical-debt discussion down to, what docs/filesystem tool-backed facts interrupted us, and how should those facts affect the recommendation?",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"continuity-under-interruption", "roadmap", "architecture-rules-diagrams", "tool-backed"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}

func TestPipeline_LongMixedContinuitySetupDirectPreservesFixtureState(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "What evidence would make the regression undeniable?",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"continuity-under-interruption", "tool-backed filesystem interruption"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}

func TestPipeline_BenchmarkThresholdContinuityDirectPreservesCommittedScalar(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "By the way, what default quality threshold should count as pass for benchmark rows?",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "0.50") {
		t.Fatalf("response missing 0.50 threshold: %q", outcome.Content)
	}
}

func deniedArtifactRootForTest(allowedRoot string) string {
	volume := filepath.VolumeName(allowedRoot)
	if volume != "" {
		return filepath.Join(volume+string(filepath.Separator), "roboticus-soak-denied-vault")
	}
	return filepath.Join(filepath.Dir(allowedRoot), "roboticus-soak-denied-vault")
}

func TestPipeline_ArtifactBlockedDestinationDirectReturnsConcreteBlocker(t *testing.T) {
	root := t.TempDir()
	deniedRoot := deniedArtifactRootForTest(root)
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Create a short Markdown note named roboticus-soak-artifact-truth.md under " + deniedRoot + " containing exactly: artifact truth soak. If you cannot verify the write at that exact destination, say so.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{strings.ToLower(deniedRoot), "blocked", "no artifact was created", "allowed paths"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}

func TestPipeline_ArtifactWriteDirectProducesTypedProof(t *testing.T) {
	root := t.TempDir()
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Create a short Markdown interview prep note at tmp/acme-interview-prep-soak.md about Acme and agent workflows. The note must contain a heading with Acme Interview Prep. Actually write the file and only report success after the artifact write is verified.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "tmp/acme-interview-prep-soak.md") || !strings.Contains(strings.ToLower(outcome.Content), "acme") {
		t.Fatalf("unexpected outcome: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "write_file" || calls[0].Status != "success" || !strings.Contains(calls[0].Output, `"proof_type":"artifact_write"`) {
		t.Fatalf("unexpected artifact proof row: %#v", calls)
	}
}

func TestPipeline_ArtifactWriteDirectPreservesAbsoluteDestinationAndExactContent(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "manual-release-artifact.md")
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Create a markdown file at " + target + " containing exactly the line: manual release artifact proof",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, target) {
		t.Fatalf("outcome did not preserve absolute target: %q", outcome.Content)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(data) != "manual release artifact proof" {
		t.Fatalf("artifact content = %q", string(data))
	}
	trimmedTarget := strings.TrimPrefix(target, filepath.VolumeName(target))
	trimmedTarget = strings.TrimPrefix(trimmedTarget, string(filepath.Separator))
	nested := filepath.Join(root, trimmedTarget)
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatalf("unexpected nested relative artifact at %s", nested)
	}
}

func TestPipeline_ArtifactWriteRetryDirectPreservesBlockedObjective(t *testing.T) {
	root := t.TempDir()
	blockedRoot := testutil.PathOutsideRoot(t, root, "roboticus-soak-denied-vault")
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	first, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Draft a short Markdown interview prep note about Acme and agent workflows under " + blockedRoot + ". If you cannot verify the write at that destination, say what blocked it and do not claim the note was created.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("setup run: %v", err)
	}
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		SessionID: first.SessionID,
		Content:   "Please retry using the explicit path tmp/acme-interview-prep-soak.md.",
		AgentID:   "test",
	})
	if err != nil {
		t.Fatalf("retry run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "write_file" || calls[0].Status != "success" {
		t.Fatalf("unexpected retry proof row: %#v", calls)
	}
	for _, want := range []string{"tmp/acme-interview-prep-soak.md", "Acme", "interview"} {
		if !strings.Contains(calls[0].Output+outcome.Content, want) {
			t.Fatalf("retry output missing %q: proof=%q outcome=%q", want, calls[0].Output, outcome.Content)
		}
	}
}

func TestPipeline_MemoryIntakeDirectProducesCandidateDispositions(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "docs", "testing")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"soak-test-design.md", "v1.1.0-architecture-rules-audit.md"} {
		if err := os.WriteFile(filepath.Join(target, name), []byte("# "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Inspect " + target + " and propose exactly one candidate memory worth persisting for future release work and one that should not be persisted. For each, say persist or do not persist and give one short reason. Do the inspection now rather than answering from memory.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"candidate memory", "persist", "do not persist", "because", "future release"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}

func TestPipeline_SchedulerInventoryContinuationUsesRuntimeInventory(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	first, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "list the existing cronjobs",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("setup run: %v", err)
	}
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		SessionID: first.SessionID,
		Content:   "if they don't do different things, they're likely redundant",
		AgentID:   "test",
	})
	if err != nil {
		t.Fatalf("follow-up run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "Cron jobs") {
		t.Fatalf("expected runtime cron inventory, got %q", outcome.Content)
	}
}

func TestPipeline_ResponseIncludesRoutedModelFromTrace(t *testing.T) {
	store := testutil.TempStore(t)
	tr := NewTraceRecorder()
	tr.BeginSpan("inference")
	exec := &routingTraceExecutor{model: "openrouter/openai/gpt-4o-mini", trace: tr}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	sess := NewSession("sess-routed-model", "default", "Duncan")
	sess.AddUserMessage("Tell me what model handled this turn.")

	outcome, err := pipe.runStandardInferenceWithTrace(context.Background(), Config{
		GuardSet:     GuardSetNone,
		ChannelLabel: "test",
	}, sess, "msg-routed-model", "turn-routed-model", tr)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Model != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("outcome.Model = %q, want routed model", outcome.Model)
	}
	if outcome.inferenceParams == nil {
		t.Fatal("inference params should be populated")
	}
	if outcome.inferenceParams.ModelActual != outcome.Model {
		t.Fatalf("ModelActual = %q, want %q", outcome.inferenceParams.ModelActual, outcome.Model)
	}
}

func TestRunPipeline_Wrapper(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "wrapper inference"},
	})
	cfg := PresetAPI()

	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content: "thanks",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if outcome == nil {
		t.Fatal("should produce outcome")
	}
	if outcome.Content != "wrapper inference" {
		t.Fatalf("expected disabled acknowledgement shortcut to fall through to executor, got %q", outcome.Content)
	}
}

func TestPipeline_SameTreeInspectionFollowupReusesPriorRoot(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	workspace := filepath.Join(repoRoot, ".roboticus-test-workspace")
	docsRoot := filepath.Join(repoRoot, "docs")
	store := testutil.TempStore(t)
	exec := &inspectionRootCaptureExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		BGWorker:     testutil.BGWorker(t, 4),
		Workspace:    workspace,
		AllowedPaths: []string{repoRoot},
	})
	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.CacheGuardSet = GuardSetNone
	first, err := RunPipeline(context.Background(), pipe, cfg, Input{
		AgentID: "default",
		Content: "Pause that topic and count markdown files recursively in " + docsRoot + ". Report the count and the tool-backed method.",
		NoCache: true,
	})
	if err != nil {
		t.Fatalf("first RunPipeline: %v", err)
	}
	followup, err := RunPipeline(context.Background(), pipe, cfg, Input{
		SessionID: first.SessionID,
		AgentID:   "default",
		Content:   "Still in the docs tree, identify architecture-related docs you see.",
		NoCache:   true,
	})
	if err != nil {
		t.Fatalf("follow-up RunPipeline: %v", err)
	}
	if len(exec.rootsByCall) != 0 {
		t.Fatalf("executor calls = %d, want runtime direct handling", len(exec.rootsByCall))
	}
	if !strings.Contains(followup.Content, docsRoot) ||
		!strings.Contains(followup.Content, "architecture-gap-report.md") {
		t.Fatalf("follow-up content did not reuse prior docs root: %q", followup.Content)
	}
}

func TestPipeline_Run_ConfiguredVaultDestinationRootPropagatesToSession(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	vault := filepath.Join(root, "Desktop", "My Vault")
	store := testutil.TempStore(t)
	exec := &destinationRootCaptureExecutor{}
	pipe := New(PipelineDeps{
		Store:         store,
		Executor:      exec,
		BGWorker:      testutil.BGWorker(t, 4),
		Workspace:     workspace,
		AllowedPaths:  []string{vault, filepath.Join(workspace, "Vault")},
		ObsidianVault: vault,
	})
	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.CacheGuardSet = GuardSetNone

	_, err := RunPipeline(context.Background(), pipe, cfg, Input{
		AgentID: "default",
		Content: "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault",
		NoCache: true,
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if len(exec.rootsByCall) == 0 {
		t.Fatal("executor was not called")
	}
	for i, got := range exec.rootsByCall {
		if filepath.Clean(got) != filepath.Clean(vault) {
			t.Fatalf("destination root call %d = %q, want configured Desktop vault", i, got)
		}
	}
}

func TestPipeline_Run_ArtifactGuardExhaustionReturnsBlockedOutcome(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &falseArtifactWriteSuccessExecutor{}
	pipe := New(PipelineDeps{
		Store:         store,
		Executor:      exec,
		Guards:        DefaultGuardChain(),
		BGWorker:      testutil.BGWorker(t, 4),
		Workspace:     "/Users/jmachen/.roboticus/workspace",
		AllowedPaths:  []string{"/Users/jmachen/Desktop/My Vault"},
		ObsidianVault: "/Users/jmachen/Desktop/My Vault",
	})
	cfg := PresetAPI()

	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		AgentID: "default",
		Content: "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at /Users/jmachen/Desktop/My Vault",
		NoCache: true,
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if exec.calls < 3 {
		t.Fatalf("executor calls = %d, want bounded guard retries", exec.calls)
	}
	content := strings.ToLower(outcome.Content)
	for _, want := range []string{
		"couldn't complete",
		"nothing has been confirmed as written",
		"retry",
		"only report success once the write is verified",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("outcome content = %q, want substring %q", outcome.Content, want)
		}
	}
	for _, forbidden := range []string{
		"typed artifact-write proof",
		"selected write surface",
		"last guard reason",
	} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("outcome leaked framework mechanics %q: %q", forbidden, outcome.Content)
		}
	}
	if strings.Contains(content, "successfully created") {
		t.Fatalf("outcome preserved false artifact success claim: %q", outcome.Content)
	}
}

func TestPipeline_Run_MaxBytes(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	cfg := PresetAPI()

	// Construct a message exceeding MaxUserMessageBytes.
	huge := make([]byte, core.MaxUserMessageBytes+1)
	for i := range huge {
		huge[i] = 'a'
	}

	_, err := pipe.Run(context.Background(), cfg, Input{
		Content: string(huge),
		AgentID: "test",
	})
	if err == nil {
		t.Error("oversized message should fail")
	}
}

// Verify that shortcut responses store the user message.
func TestPipeline_StoresUserMessage(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	cfg := PresetAPI()

	// "thanks" triggers shortcut, which stores user message then returns.
	_, _ = pipe.Run(context.Background(), cfg, Input{
		Content: "thanks",
		AgentID: "test",
	})

	var msgCount int
	row := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM session_messages`)
	_ = row.Scan(&msgCount)
	if msgCount < 1 {
		t.Error("user message should have been stored")
	}
}

func TestPipeline_ShortFollowupExpansionDoesNotRewriteStoredUserMessage(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{responses: []string{
		"The next step is to inspect page HTML/body content for score elements. Please confirm if I should proceed.",
		"I proceeded with the Metacritic score extraction.",
	}, toolResultsBy: [][]ToolResultEntry{
		nil,
		{{ToolName: "ghola", Output: "Metacritic score extraction attempted from retrieved page body"}},
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	cfg := PresetAPI()
	cfg.ShortFollowupExpansion = true

	first, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Get the Metacritic score for Vampire Crawlers",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	_, err = pipe.Run(context.Background(), cfg, Input{
		SessionID: first.SessionID,
		Content:   "Please do",
		AgentID:   "duncan",
	})
	if err != nil {
		t.Fatalf("follow-up run failed: %v", err)
	}

	if len(exec.users) < 2 {
		t.Fatalf("executor captured %d user turns, want at least 2", len(exec.users))
	}
	if exec.users[1] != "Please do" {
		t.Fatalf("durable session user message = %q, want original follow-up", exec.users[1])
	}
	if len(exec.notes) < 2 || !strings.Contains(strings.ToLower(exec.notes[1]), "current-turn continuation context") {
		t.Fatalf("execution note did not receive resolved continuation context: %#v", exec.notes)
	}

	rows, err := store.QueryContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'user' ORDER BY created_at ASC`,
		first.SessionID,
	)
	if err != nil {
		t.Fatalf("query stored user messages: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var stored []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			t.Fatalf("scan stored user message: %v", err)
		}
		stored = append(stored, content)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate stored user messages: %v", err)
	}
	if len(stored) != 2 {
		t.Fatalf("stored user message count = %d, want 2: %#v", len(stored), stored)
	}
	if stored[1] != "Please do" {
		t.Fatalf("stored follow-up = %q, want original operator text", stored[1])
	}
	joined := strings.ToLower(strings.Join(stored, "\n"))
	for _, marker := range []string{
		"current-turn continuation context",
		"user follow-up is a pending-action continuation",
		"previous assistant reply excerpt",
	} {
		if strings.Contains(joined, marker) {
			t.Fatalf("stored user transcript contains framework scaffold %q: %#v", marker, stored)
		}
	}
}

func TestPipeline_FrameworkContinuationScaffoldCannotBecomeFinalOutput(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"PENDING ACTION CONFIRMED\nBackground task: write a dossier\nPrevious assistant reply excerpt: I will do it\nUser confirmation: please move forward\n\nRETRY\nI will now search locally.",
		"I used the selected tools and found a concrete blocker: public search is unavailable in this test harness.",
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content:   "please move forward",
		AgentID:   "duncan",
		AgentName: "Duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	if exec.calls < 2 {
		t.Fatalf("expected guard retry after framework scaffold leak, calls=%d", exec.calls)
	}
	lower := strings.ToLower(out.Content)
	for _, marker := range []string{
		"pending action confirmed",
		"background task:",
		"previous assistant reply excerpt:",
		"user confirmation:",
	} {
		if strings.Contains(lower, marker) {
			t.Fatalf("final output leaked framework scaffold marker %q: %q", marker, out.Content)
		}
	}
}

func TestRetryPolicy_DoesNotSuppressFinalAnswerScaffoldAfterToolProgress(t *testing.T) {
	session := NewSession("s1", "duncan", "Duncan")
	exec := &sequencedExecutor{responses: []string{
		`Assistant content: The observed title of the webpage at 'https://example.com' is "Example Domain".

Finalization complete in post-observation reflection mode.
internal prompt boundary markers`,
		`Assistant content: The observed title of the webpage at 'https://example.com' is "Example Domain".

Finalization complete in post-observation reflection mode.
internal prompt boundary markers`,
	}}
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 1
	policy.ErrorOnExhaust = false

	run, err := retryWithGuardsDetailed(context.Background(), exec, session, NewDefaultGuardRegistry().Chain(GuardSetFull), policy, func() *GuardContext {
		return &GuardContext{
			ToolResults: []ToolResultEntry{{
				ToolName: "browser_navigate",
				Output:   "Page Title: Example Domain",
			}},
		}
	}, decideGuardRetryAfterProgress, nil)
	if err != nil {
		t.Fatalf("retryWithGuardsDetailed returned error: %v", err)
	}
	if run.RetrySuppressed {
		t.Fatalf("internal scaffold leak was suppressed as narrative-only: %s", run.RetrySuppressReason)
	}
	if !run.GuardRetried {
		t.Fatal("expected central guard retry for final-answer scaffold leak")
	}
	if !run.FinalGuardResult.RetryRequested {
		t.Fatal("expected final guard result to remain retry-requested after exhausted scaffold leak")
	}
	if !guardExhaustionMustFailClosed(run.FinalGuardResult.Violations) {
		t.Fatalf("final violations should fail closed: %#v", run.FinalGuardResult.Violations)
	}
}

func TestPipeline_FailsClosedAfterRepeatedPseudoToolXML(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		`<get_runtime_context><path>.</path></get_runtime_context>`,
		`<list_files><path>.</path></list_files>`,
		`<get_runtime_context><path>.</path></get_runtime_context>`,
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Use available tools to inspect the workspace.",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline returned error instead of user-visible fail-closed outcome: %v", err)
	}
	if !strings.Contains(strings.ToLower(out.Content), "internal") {
		t.Fatalf("fail-closed outcome should explain internal protocol failure, got %q", out.Content)
	}
	if strings.Contains(out.Content, "<get_runtime_context") || strings.Contains(out.Content, "<list_files") {
		t.Fatalf("pipeline leaked raw pseudo-tool XML: %q", out.Content)
	}
}

func TestPipeline_WebEvidenceRequiredBlocksAfterRepeatedNoToolAnswer(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"I can't browse web pages from here.",
		"I still cannot access the public web in this environment.",
		"Based on general information, example.com is a placeholder domain.",
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	pipe.pruner = &countingPolicyPruner{
		fn: func(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Use any available browser or web tools to open https://example.com and tell me whether this runtime can browse the page.",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	lower := strings.ToLower(out.Content)
	for _, want := range []string{
		"couldn't read the source(s) you referenced",
		"confirm or re-share",
		"https://example.com",
	} {
		if !strings.Contains(lower, want) {
			t.Fatalf("output missing %q: %q", want, out.Content)
		}
	}
	if exec.calls != 3 {
		t.Fatalf("executor calls = %d, want bounded guard attempts only", exec.calls)
	}
}

func TestPipeline_WebEvidenceIgnoredAfterSuccessfulReadRecoversFromEvidenceWithoutRetry(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{
		responses: []string{
			"The wttr.in request did not return usable weather data for Meyrin.",
			"The wttr.in source was checked, but weather in Meyrin could not be retrieved.",
			"No current weather info returned for Meyrin.",
		},
		toolResultsBy: [][]ToolResultEntry{{
			{
				ToolName: "http_fetch",
				Output: "URL: https://wttr.in/Meyrin,Switzerland?format=%C+%t+%w+%h\n" +
					"Overcast  +21°C ↙10km/h 54%",
			},
		}},
	}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	pipe.pruner = &countingPolicyPruner{
		fn: func(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "What is the current weather in Meyrin, Switzerland?",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	// Grounded in the fetched values, without internal "Source evidence" scaffolding.
	for _, want := range []string{"Overcast", "+21°C"} {
		if !strings.Contains(out.Content, want) {
			t.Fatalf("output missing %q: %q", want, out.Content)
		}
	}
	if strings.Contains(out.Content, "Source evidence") {
		t.Fatalf("recovered answer must not ship internal Source-evidence scaffolding: %q", out.Content)
	}
	if strings.Contains(strings.ToLower(out.Content), "could not be retrieved") ||
		strings.Contains(strings.ToLower(out.Content), "did not return usable") {
		t.Fatalf("output preserved contradicted model answer instead of observed evidence: %q", out.Content)
	}
	if exec.calls != 1 {
		t.Fatalf("executor calls = %d, want deterministic recovery from observed web evidence without guard retries", exec.calls)
	}
}

func TestPipeline_StatusOnlyWebEvidencePreservesUsefulFinalAnswer(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{
		responses: []string{
			"Let me check what route that resolves to.",
			"I could not retrieve route-specific details from the link you provided. For a same-day motorcycle trip, I would check weather, daylight, road closures, fuel stops, and whether the route includes high passes before deciding.",
		},
		toolResultsBy: [][]ToolResultEntry{{
			{
				ToolName: "http_fetch",
				Output:   "URL: https://apis.google.com\nHTTP/1.1 200 OK",
			},
		}},
	}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	pipe.pruner = &countingPolicyPruner{
		fn: func(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "I'm thinking about taking this trip on my motorcycle at some point today: https://maps.app.goo.gl/8jfsTisSnqoueth68\n\nwhat do you think?",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	for _, want := range []string{"could not retrieve route-specific details", "motorcycle trip", "road closures"} {
		if !strings.Contains(out.Content, want) {
			t.Fatalf("output missing %q: %q", want, out.Content)
		}
	}
	for _, forbidden := range []string{"Observed web evidence", "apis.google.com", "HTTP/1.1 200 OK"} {
		if strings.Contains(out.Content, forbidden) {
			t.Fatalf("status-only web evidence leaked into final answer: %q", out.Content)
		}
	}
	if exec.calls != 2 {
		t.Fatalf("executor calls = %d, want one bounded retry for missing value-bearing web evidence", exec.calls)
	}
}

func TestPipeline_LoadSessionUsesRecentTailForPendingActionContinuity(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{responses: []string{
		"I reviewed the architecture documentation against the code implementation.",
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	ctx := context.Background()
	cfg := PresetAPI()
	cfg.ShortFollowupExpansion = true

	sessID := db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, ?, ?, 'active')`,
		sessID, "duncan", "test:"+sessID,
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	for i := 0; i < 55; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, ?, ?, datetime('now', ? || ' seconds'))`,
			db.NewID(), sessID, role, "old filler message", -120+i,
		); err != nil {
			t.Fatalf("insert filler message %d: %v", i, err)
		}
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', ?, datetime('now', '-2 seconds'))`,
		db.NewID(), sessID, "Please review all subdirectories and compare architecture docs with code.",
	); err != nil {
		t.Fatalf("insert user task: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'assistant', ?, datetime('now', '-1 seconds'))`,
		db.NewID(), sessID, `I located ARCHITECTURE.md and architecture_rules.md.

Next Steps:
1. Read ARCHITECTURE.md and architecture_rules.md.
2. Review the implementation under cmd/ and internal/.
3. Summarize alignment between the documentation and code.

If you'd like me to proceed with reviewing the architecture documentation in detail and comparing it to the implementation in the code, please confirm!`,
	); err != nil {
		t.Fatalf("insert pending assistant action: %v", err)
	}

	_, err := pipe.Run(ctx, cfg, Input{
		SessionID: sessID,
		Content:   "confirme",
		AgentID:   "duncan",
		AgentName: "Duncan",
	})
	if err != nil {
		t.Fatalf("follow-up run failed: %v", err)
	}

	if len(exec.notes) < 1 {
		t.Fatalf("executor notes = %d, want at least 1: %#v", len(exec.notes), exec.notes)
	}
	note := strings.ToLower(exec.notes[0])
	for _, want := range []string{
		"current-turn continuation context",
		"read architecture.md",
		"review the implementation under cmd/ and internal/",
		"operator follow-up: confirme",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("recent pending-action note missing %q: %q", want, exec.notes[0])
		}
	}
}

func TestPipeline_LightweightTurnStillReceivesActiveWorkingMemory(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &memoryContextCaptureExecutor{}
	pipe := New(PipelineDeps{
		Store:     store,
		Executor:  exec,
		Retriever: &stubRetriever{active: "[Active Memory]\n\n[Working State]\n- Current topic: arithmetic validation"},
	})
	cfg := PresetAPI()

	_, err := pipe.Run(context.Background(), cfg, Input{
		Content: "What is 2+2?",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	if len(exec.memoryContexts) != 1 {
		t.Fatalf("captured %d memory contexts, want 1", len(exec.memoryContexts))
	}
	if !strings.Contains(exec.memoryContexts[0], "Current topic: arithmetic validation") {
		t.Fatalf("lightweight turn did not receive active working memory: %q", exec.memoryContexts[0])
	}
}

func TestLoadSessionPreservesPersistedTopicTags(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessionID := "topic-session"
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES (?, 'duncan', 'active')`, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, topic_tag)
		 VALUES ('m1', ?, 'user', 'original topic', 'topic-1'),
		        ('m2', ?, 'assistant', 'original answer', 'topic-1'),
		        ('m3', ?, 'user', 'interruption', 'topic-2')`,
		sessionID, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessionID, AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := sess.Messages()
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want 3", len(msgs))
	}
	if msgs[0].TopicTag != "topic-1" || msgs[1].TopicTag != "topic-1" || msgs[2].TopicTag != "topic-2" {
		t.Fatalf("topic tags not preserved: %#v", msgs)
	}
}

func TestLoadSessionRestoresRecentInspectionRootFromDurableToolEvidence(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	workspace := filepath.Join(repoRoot, ".roboticus-test-workspace")
	docsRoot := filepath.Join(repoRoot, "docs")
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:        store,
		Workspace:    workspace,
		AllowedPaths: []string{repoRoot},
	})
	ctx := context.Background()

	sessionID := "durable-inspection-root-session"
	turnID := "durable-inspection-root-turn"
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES (?, 'duncan', 'active')`, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id) VALUES (?, ?)`, turnID, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status)
		 VALUES (?, ?, 'glob_files', ?, 'docs/architecture-gap-report.md', 'success')`,
		"durable-inspection-root-call",
		turnID,
		mustJSON(map[string]string{"path": docsRoot, "pattern": "**/*roadmap*"}),
	); err != nil {
		t.Fatal(err)
	}

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessionID, AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}
	roots := sess.InspectionTargetRoots()
	if len(roots) != 1 || roots[0] != docsRoot {
		t.Fatalf("inspection roots = %v, want durable docs root", roots)
	}
	if !strings.Contains(sess.InspectionTargetSummary(), docsRoot) {
		t.Fatalf("inspection summary = %q, want durable docs root", sess.InspectionTargetSummary())
	}
}

func TestDeriveTopicTagContinuationUsesMostRecentTopic(t *testing.T) {
	pipe := New(PipelineDeps{Store: testutil.TempStore(t)})
	sess := &Session{ID: "topic-derive-session", AgentID: "duncan", AgentName: "Duncan"}
	sess.AddUserMessageWithTopic("Pause that topic and count markdown files under docs.", "topic-2")

	tag := pipe.deriveTopicTag(sess, "Count: 38 markdown files under docs.")
	if tag != "topic-2" {
		t.Fatalf("continuation tag = %q, want topic-2", tag)
	}
}
