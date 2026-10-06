package session

import (
	"encoding/json"
	"strings"
	"testing"

	"kopos/internal/llm"
)

func TestAddAssistantMessage_SeparatesHistoryFromPendingToolCalls(t *testing.T) {
	s := New("sess-1", "agent-1", "Duncan")
	toolCalls := []llm.ToolCall{
		{
			ID:   "call_obsidian",
			Type: "function",
			Function: llm.ToolCallFunc{
				Name:      "obsidian_write",
				Arguments: `{"path":"note-a.md","content":"# A"}`,
			},
		},
		{
			ID:   "call_search",
			Type: "function",
			Function: llm.ToolCallFunc{
				Name:      "search_memories",
				Arguments: `{"query":"checkpoint note","limit":5}`,
			},
		},
	}

	s.AddAssistantMessage("", toolCalls)
	s.AddToolResult("call_obsidian", "obsidian_write", "wrote note-a.md", false)
	s.AddToolResult("call_search", "search_memories", "no results", false)

	msgs := s.Messages()
	if len(msgs) == 0 {
		t.Fatal("expected assistant message history")
	}
	if len(msgs[0].ToolCalls) != 2 {
		t.Fatalf("assistant history tool call count = %d, want 2", len(msgs[0].ToolCalls))
	}
	if msgs[0].ToolCalls[0].ID != "call_obsidian" {
		t.Fatalf("assistant history tool call[0] id = %q, want call_obsidian", msgs[0].ToolCalls[0].ID)
	}
	if msgs[0].ToolCalls[1].ID != "call_search" {
		t.Fatalf("assistant history tool call[1] id = %q, want call_search", msgs[0].ToolCalls[1].ID)
	}
	if msgs[0].ToolCalls[0].Function.Name != "obsidian_write" {
		t.Fatalf("assistant history tool call[0] name = %q, want obsidian_write", msgs[0].ToolCalls[0].Function.Name)
	}
	if msgs[0].ToolCalls[1].Function.Name != "search_memories" {
		t.Fatalf("assistant history tool call[1] name = %q, want search_memories", msgs[0].ToolCalls[1].Function.Name)
	}
	if len(s.PendingToolCalls()) != 0 {
		t.Fatalf("pending tool calls = %d, want 0", len(s.PendingToolCalls()))
	}
}

func TestPendingToolCalls_ReturnsDefensiveCopy(t *testing.T) {
	s := New("sess-2", "agent-1", "Duncan")
	s.AddAssistantMessage("", []llm.ToolCall{{
		ID:   "call_ctx",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "get_runtime_context",
			Arguments: `{}`,
		},
	}})

	pending := s.PendingToolCalls()
	pending[0].Function.Name = "mutated"

	again := s.PendingToolCalls()
	if again[0].Function.Name != "get_runtime_context" {
		t.Fatalf("pending tool call name = %q, want get_runtime_context", again[0].Function.Name)
	}
}

func TestAddAssistantMessageWithReasoning_PreservesProviderSideChannel(t *testing.T) {
	s := New("sess-reasoning", "agent-1", "Duncan")
	toolCalls := []llm.ToolCall{{
		ID:   "call_1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "search",
			Arguments: `{"query":"metacritic"}`,
		},
	}}

	s.AddAssistantMessageWithReasoning("", "reasoning needed for provider continuation", toolCalls, "think")

	msgs := s.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	if msgs[0].ReasoningContent != "reasoning needed for provider continuation" {
		t.Fatalf("reasoning content = %q", msgs[0].ReasoningContent)
	}
	if msgs[0].Content != "" {
		t.Fatalf("content = %q, want empty", msgs[0].Content)
	}
	if len(msgs[0].ToolCalls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(msgs[0].ToolCalls))
	}
}

func TestAddToolResultWithMetadata_PreservesTypedToolMetadata(t *testing.T) {
	s := New("sess-3", "agent-1", "Duncan")
	meta := json.RawMessage(`{"proof_type":"artifact_write","artifact_kind":"workspace_file","path":"tmp/out.txt"}`)

	s.AddToolResultWithMetadata("call-1", "write_file", `{"proof_type":"artifact_write"}`, meta, false)

	msgs := s.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	if string(msgs[0].Metadata) != string(meta) {
		t.Fatalf("metadata = %s, want %s", msgs[0].Metadata, meta)
	}
}

func TestAddToolResultWithContentParts_CarriesMultimodalIntoContext(t *testing.T) {
	s := New("sess-cam", "agent-1", "Duncan")
	part := llm.ContentPart{
		Type:       llm.ContentPartCameraFrame,
		MediaType:  llm.MediaTypeImageJPEG,
		Data:       "YmFzZTY0",
		Provenance: llm.ProvenanceAgentCaptured,
		Consent:    llm.ConsentGranted,
		Retention:  llm.RetentionEphemeral,
	}

	s.AddToolResultWithContentParts("call-1", "camera_capture", "Captured a frame.", nil, []llm.ContentPart{part}, false)

	msgs := s.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	if len(msgs[0].ContentParts) != 1 {
		t.Fatalf("tool result must carry the content part into context, got %d parts", len(msgs[0].ContentParts))
	}
	if msgs[0].ContentParts[0].Data != "YmFzZTY0" || msgs[0].ContentParts[0].Type != llm.ContentPartCameraFrame {
		t.Fatalf("content part not preserved: %#v", msgs[0].ContentParts[0])
	}
	if msgs[0].Role != "tool" || msgs[0].ToolCallID != "call-1" {
		t.Fatalf("tool result message shape wrong: role=%q id=%q", msgs[0].Role, msgs[0].ToolCallID)
	}
	if strings.TrimSpace(msgs[0].Content) == "" {
		t.Fatalf("text summary should accompany the image part")
	}
}

func TestAddAssistantMessageWithPhase_TracksLatestAssistantProvenance(t *testing.T) {
	s := New("sess-3b", "agent-1", "Duncan")

	s.AddAssistantMessageWithPhase("draft answer", nil, "think")
	if got := s.LastAssistantPhase(); got != "think" {
		t.Fatalf("LastAssistantPhase after think = %q, want think", got)
	}

	s.AddAssistantMessageWithPhase("refined answer", nil, "reflect")
	if got := s.LastAssistantPhase(); got != "reflect" {
		t.Fatalf("LastAssistantPhase after reflect = %q, want reflect", got)
	}
}

func TestPendingActionArtifact_DerivedFromAssistantProceedPrompt(t *testing.T) {
	s := New("sess-pending", "agent-1", "Duncan")
	s.AddAssistantMessage("I need to proceed by examining the retrieved HTML content and extracting the relevant game scores. Please confirm if you would like me to proceed with this method.", nil)

	artifact := s.PendingActionArtifact()
	if artifact == nil {
		t.Fatal("expected pending action artifact")
	}
	rendered := artifact.Render()
	for _, want := range []string{
		"PENDING ACTION",
		"PROPOSED ACTION",
		"retrieved HTML content",
		"CONFIRMATION PROMPT",
		"Please confirm",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("pending action artifact missing %q: %q", want, rendered)
		}
	}
}

func TestPendingActionArtifact_DerivedFromBlockedArtifactWrite(t *testing.T) {
	s := New("sess-blocked-write", "agent-1", "Duncan")
	s.AddAssistantMessage("I could not complete the requested artifact write. No file or note has been verified as written. Requested destination: /Users/operator/Desktop/My Vault. If you want me to retry, keep the same document request and provide or confirm the exact path; I should only report success after the write is verified.", nil)

	artifact := s.PendingActionArtifact()
	if artifact == nil {
		t.Fatal("expected blocked artifact write to become pending action state")
	}
	rendered := artifact.Render()
	for _, want := range []string{
		"PENDING ACTION",
		"Retry the requested artifact write",
		"operator-provided destination/path",
		"blocked_artifact_write",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("blocked write pending action missing %q: %q", want, rendered)
		}
	}
}

func TestPendingActionArtifact_DerivedFromStructuredNextStepsWithoutConfirmationCue(t *testing.T) {
	s := New("sess-structured-pending", "agent-1", "Duncan")
	s.AddAssistantMessage(`The project contains architecture documents in docs/ and the repository root.

Next Steps:
1. Review ARCHITECTURE.md and architecture_rules.md.
2. Compare those rules against cmd/, internal/, and docs/.
3. Summarize architecture/documentation alignment.`, nil)

	artifact := s.PendingActionArtifact()
	if artifact == nil {
		t.Fatal("expected pending action artifact from structured next steps")
	}
	if artifact.Evidence != "structured_next_steps" {
		t.Fatalf("Evidence = %q, want structured_next_steps", artifact.Evidence)
	}
	for _, want := range []string{
		"Review ARCHITECTURE.md",
		"Compare those rules",
		"Summarize architecture",
	} {
		if !strings.Contains(artifact.ProposedAction, want) {
			t.Fatalf("ProposedAction missing %q: %q", want, artifact.ProposedAction)
		}
	}
}

func TestPendingActionArtifact_NotCreatedForOrdinarySuggestion(t *testing.T) {
	s := New("sess-no-pending", "agent-1", "Duncan")
	s.AddAssistantMessage("You could inspect the HTML next if useful.", nil)

	if artifact := s.PendingActionArtifact(); artifact != nil {
		t.Fatalf("ordinary suggestion should not create pending action: %#v", artifact)
	}
}

func TestSession_RequiredActionEvidenceDefensiveCopy(t *testing.T) {
	s := New("sess-required-evidence", "agent-1", "Duncan")
	source := []string{"artifact_write", "artifact_write", " "}
	s.SetRequiredActionEvidence(source)
	source[0] = "mutated"

	got := s.RequiredActionEvidence()
	if len(got) != 1 || got[0] != "artifact_write" {
		t.Fatalf("required evidence = %#v, want artifact_write", got)
	}
	got[0] = "mutated"
	again := s.RequiredActionEvidence()
	if len(again) != 1 || again[0] != "artifact_write" {
		t.Fatalf("required evidence was not defensively copied: %#v", again)
	}
}

func TestSession_ExpectedArtifactPathsDefensiveCopy(t *testing.T) {
	s := New("sess-expected-artifacts", "agent-1", "Duncan")
	source := []string{"tmp/out.md", "TMP/out.md", " "}
	s.SetExpectedArtifactPaths(source)
	source[0] = "mutated"

	got := s.ExpectedArtifactPaths()
	if len(got) != 1 || got[0] != "tmp/out.md" {
		t.Fatalf("expected artifacts = %#v, want tmp/out.md", got)
	}
	got[0] = "mutated"
	again := s.ExpectedArtifactPaths()
	if len(again) != 1 || again[0] != "tmp/out.md" {
		t.Fatalf("expected artifacts were not defensively copied: %#v", again)
	}
}

func TestSession_ExpectedSourceURLsDefensiveCopy(t *testing.T) {
	s := New("sess-expected-source-urls", "agent-1", "Duncan")
	source := []string{"https://example.com", "https://example.com", "https://kopos.ai", " "}
	s.SetExpectedSourceURLs(source)
	source[0] = "https://mutated.invalid"

	got := s.ExpectedSourceURLs()
	if len(got) != 2 || got[0] != "https://example.com" || got[1] != "https://kopos.ai" {
		t.Fatalf("expected source URLs = %#v", got)
	}
	got[0] = "https://mutated.invalid"
	again := s.ExpectedSourceURLs()
	if len(again) != 2 || again[0] != "https://example.com" {
		t.Fatalf("expected source URLs were not defensively copied: %#v", again)
	}
}

func TestBuildTOTOF_UsesObservationWindowAndOpenIssues(t *testing.T) {
	s := New("sess-4", "agent-1", "Duncan")
	s.AddUserMessage("What is 2 + 2?")
	s.AddAssistantMessage("", []llm.ToolCall{{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "calculator",
			Arguments: `{"expression":"2+2"}`,
		},
	}})
	s.AddToolResult("call-1", "calculator", "4", false)
	s.AddSystemMessage("Your previous response failed verification: unsupported certainty on a derivable answer.")

	totof := s.BuildTOTOF("Finalize directly unless more execution is strictly required.")
	if got := totof.UserTask; got != "What is 2 + 2?" {
		t.Fatalf("UserTask = %q, want original user task", got)
	}
	if len(totof.AuthoritativeObservedResult) != 1 || totof.AuthoritativeObservedResult[0] != "4" {
		t.Fatalf("AuthoritativeObservedResult = %#v, want [\"4\"]", totof.AuthoritativeObservedResult)
	}
	if len(totof.ToolOutcomes) != 1 {
		t.Fatalf("ToolOutcomes = %d, want 1", len(totof.ToolOutcomes))
	}
	if totof.ToolOutcomes[0].ToolName != "calculator" || totof.ToolOutcomes[0].Status != "ok" {
		t.Fatalf("ToolOutcome = %#v", totof.ToolOutcomes[0])
	}
	if len(totof.OpenIssues) != 1 || !strings.Contains(totof.OpenIssues[0], "failed verification") {
		t.Fatalf("OpenIssues = %#v, want verifier issue", totof.OpenIssues)
	}
	msgs := totof.Messages()
	if len(msgs) != 2 {
		t.Fatalf("TOTOF messages = %d, want 2", len(msgs))
	}
	if msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("TOTOF message roles = %q, %q, want system/user", msgs[0].Role, msgs[1].Role)
	}
	if strings.Contains(msgs[1].Content, "tool_calls") {
		t.Fatalf("TOTOF payload should not replay raw tool-call transcript: %q", msgs[1].Content)
	}
	if !strings.Contains(msgs[1].Content, "TASK") || !strings.Contains(msgs[1].Content, "KEY TOOL OUTCOMES") {
		t.Fatalf("TOTOF payload missing required sections: %q", msgs[1].Content)
	}
}

func TestBuildContinuationArtifact_PreservesCanonicalObservationState(t *testing.T) {
	s := New("sess-5", "agent-1", "Duncan")
	s.AddUserMessage("Read the config file and summarize the model settings.")
	s.AddAssistantMessage("", []llm.ToolCall{{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "list_directory",
			Arguments: `{"path":"."}`,
		},
	}})
	s.AddToolResult("call-1", "list_directory", "FIRMWARE.toml\nOS.toml", false)

	artifact := s.BuildContinuationArtifact("Need to read the main config file before summarizing it.", "Continue execution from canonical continuation state.")
	if artifact.Task != "Read the config file and summarize the model settings." {
		t.Fatalf("Task = %q, want original task", artifact.Task)
	}
	if len(artifact.AuthoritativeObservations) != 1 || !strings.Contains(artifact.AuthoritativeObservations[0], "FIRMWARE.toml") {
		t.Fatalf("AuthoritativeObservations = %#v, want directory listing", artifact.AuthoritativeObservations)
	}
	if len(artifact.ToolOutcomes) != 1 || artifact.ToolOutcomes[0].ToolName != "list_directory" {
		t.Fatalf("ToolOutcomes = %#v, want list_directory outcome", artifact.ToolOutcomes)
	}
	if artifact.RemainingWork != "Need to read the main config file before summarizing it." {
		t.Fatalf("RemainingWork = %q", artifact.RemainingWork)
	}
	msgs := artifact.Messages()
	if len(msgs) != 2 {
		t.Fatalf("continuation messages = %d, want 2", len(msgs))
	}
	if msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("continuation roles = %q, %q, want system/user", msgs[0].Role, msgs[1].Role)
	}
	if !strings.Contains(msgs[1].Content, "REMAINING WORK") {
		t.Fatalf("continuation payload missing REMAINING WORK: %q", msgs[1].Content)
	}
	if strings.Contains(msgs[1].Content, "tool_calls") {
		t.Fatalf("continuation payload should not replay raw tool-call transcript: %q", msgs[1].Content)
	}

	s.SetContinuationArtifact(&artifact)
	consumed := s.ConsumeContinuationArtifact()
	if consumed == nil || consumed.RemainingWork != artifact.RemainingWork {
		t.Fatalf("consumed continuation = %#v, want remaining work %q", consumed, artifact.RemainingWork)
	}
	if again := s.ConsumeContinuationArtifact(); again != nil {
		t.Fatalf("continuation artifact should be one-shot, got %#v", again)
	}
}

// Context that is not an instruction goes in front of the turn's user message, so the user's
// instruction stays the last thing the model reads (v1.7.0 RCA continuity_topic_anchor_ready:
// 16/16 correct with the instruction last, 1/16 with context after it).
func TestAddSystemMessageBeforeLatestUser(t *testing.T) {
	s := New("s", "a", "n")
	s.AddUserMessage("earlier question")
	s.AddAssistantMessage("earlier answer", nil)
	s.AddUserMessage("current question")
	s.AddSystemMessageBeforeLatestUser("[Memory Context]\nfacts")

	msgs := s.Messages()
	if got := msgs[len(msgs)-1]; got.Role != "user" || got.Content != "current question" {
		t.Fatalf("the current user message must stay last, got %+v", got)
	}
	if got := msgs[len(msgs)-2]; got.Role != "system" || !strings.HasPrefix(got.Content, "[Memory Context]") {
		t.Fatalf("the memory block must sit directly before the current user message, got %+v", got)
	}

	empty := New("s", "a", "n")
	empty.AddSystemMessageBeforeLatestUser("note")
	if m := empty.Messages(); len(m) != 1 || m[0].Content != "note" {
		t.Fatalf("with no user message the note is appended, got %+v", m)
	}
}
