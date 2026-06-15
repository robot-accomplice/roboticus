// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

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
