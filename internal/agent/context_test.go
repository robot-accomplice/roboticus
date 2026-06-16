package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestSplitSentences(t *testing.T) {
	tests := []struct {
		input string
		count int
	}{
		{"Hello world.", 1},
		{"Hello. World.", 2},
		{"What? Yes! OK.", 3},
		{"No punctuation", 1},
		{"", 0},
		{"Multiple. Sentences. In a row. Here.", 4},
		{"Dr. Smith is here.", 2}, // "Dr." splits (simple algorithm, no abbreviation awareness)
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := splitSentences(tt.input)
			if len(got) != tt.count {
				t.Errorf("splitSentences(%q) = %d sentences %v, want %d", tt.input, len(got), got, tt.count)
			}
		})
	}
}

func TestSemanticCompress_ShortContent(t *testing.T) {
	// Content with ≤2 sentences should be returned as-is.
	content := "Short response."
	got := extractSalientSentences(content)
	if got != content {
		t.Errorf("short content: got %q, want %q", got, content)
	}
}

func TestSemanticCompress_ReducesLength(t *testing.T) {
	// Long content with many sentences should be compressed.
	sentences := []string{
		"The system architecture uses a pipeline pattern.",
		"Each stage processes the input independently.",
		"Working memory stores active session context.",
		"Episodic memory tracks past events with decay.",
		"Semantic memory holds structured knowledge.",
		"Procedural memory records tool usage statistics.",
		"Relationship memory tracks entity interactions.",
		"The guard chain validates all output before delivery.",
	}
	content := strings.Join(sentences, " ")
	got := extractSalientSentences(content)
	if len(got) >= len(content) {
		t.Errorf("compressed length %d >= original %d", len(got), len(content))
	}
	if len(got) == 0 {
		t.Error("compressed content should not be empty")
	}
}

func TestSemanticCompress_PreservesFirstSentence(t *testing.T) {
	content := "The main conclusion is important. " +
		"Some filler content here. More filler. " +
		"Even more filler text. And yet more filler. " +
		"Additional padding. Extra content. The end."
	got := extractSalientSentences(content)
	// First sentence should be preserved (positional bonus).
	if !strings.Contains(got, "main conclusion") {
		t.Errorf("first sentence not preserved: %q", got)
	}
}

func TestContainsNumber(t *testing.T) {
	if !containsNumber("abc123") {
		t.Error("should detect numbers in abc123")
	}
	if containsNumber("abcdef") {
		t.Error("should not detect numbers in abcdef")
	}
	if containsNumber("") {
		t.Error("empty string should not contain numbers")
	}
}

func TestStageFromExcess(t *testing.T) {
	tests := []struct {
		ratio float64
		want  CompactionStage
	}{
		{0.5, StageVerbatim},
		{1.0, StageVerbatim},
		{1.2, StageSelectiveTrim},
		{1.5, StageSelectiveTrim},
		{2.0, StageSemanticCompress},
		{2.5, StageSemanticCompress},
		{3.5, StageTopicExtract},
		{4.0, StageTopicExtract},
		{5.0, StageSkeleton},
		{10.0, StageSkeleton},
	}

	for _, tt := range tests {
		got := stageFromExcess(tt.ratio)
		if got != tt.want {
			t.Errorf("stageFromExcess(%f) = %v, want %v", tt.ratio, got, tt.want)
		}
	}
}

func TestIsSocialFiller(t *testing.T) {
	fillers := []string{"ok", "thanks", "hello", "hi", "hey", "sure", "yes", "no", "okay"}
	for _, f := range fillers {
		if !isSocialFiller(f) {
			t.Errorf("isSocialFiller(%q) = false, want true", f)
		}
	}

	nonFillers := []string{"Can you help me with this code?", "What is the weather today?", ""}
	for _, nf := range nonFillers {
		if isSocialFiller(nf) {
			t.Errorf("isSocialFiller(%q) = true, want false", nf)
		}
	}
}

func TestContextBuilder_BuildRequestWithTrailingSystemOverlay_LayersAfterHistory(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetSystemPrompt("base system prompt")
	sess := NewSession("ctx-overlay-sess", "agent-1", "TestBot")
	sess.AddUserMessage("user asks something")
	sess.AddAssistantMessage("assistant replies", nil)

	req := cb.BuildRequestWithTrailingSystemOverlay(sess, []string{"overlay note A", "overlay note B"})
	msgs := req.Messages
	if len(msgs) < 4 {
		t.Fatalf("len(messages)=%d, want at least base system + user + assistant + 2 overlay", len(msgs))
	}
	n := len(msgs)
	if msgs[n-2].Role != "system" || msgs[n-2].Content != "overlay note A" {
		t.Fatalf("penultimate msg role=%q content=%q", msgs[n-2].Role, msgs[n-2].Content)
	}
	if msgs[n-1].Role != "system" || msgs[n-1].Content != "overlay note B" {
		t.Fatalf("last msg role=%q content=%q", msgs[n-1].Role, msgs[n-1].Content)
	}
	userIdx, asstIdx := -1, -1
	for i, m := range msgs {
		if m.Role == "user" && strings.Contains(m.Content, "user asks something") {
			userIdx = i
		}
		if m.Role == "assistant" && m.Content == "assistant replies" {
			asstIdx = i
		}
	}
	if userIdx < 0 || asstIdx < 0 {
		t.Fatalf("history not found: userIdx=%d asstIdx=%d", userIdx, asstIdx)
	}
	if asstIdx >= n-2 {
		t.Fatalf("conversation history must precede trailing overlay (assistant at %d, overlay starts at %d)", asstIdx, n-2)
	}
}

func TestContextBuilder_PreservesReasoningContentForToolContinuation(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetSystemPrompt("base system prompt")
	sess := NewSession("ctx-reasoning-tool", "agent-1", "TestBot")
	sess.AddUserMessage("Do you have memories stored?")
	sess.AddAssistantMessageWithReasoning("", "I need to inspect memory state before answering.", []llm.ToolCall{{
		ID:   "call_memory_stats",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "get_memory_stats",
			Arguments: `{}`,
		},
	}}, "think")
	sess.AddToolResult("call_memory_stats", "get_memory_stats", `{"working":1733}`, false)

	req := cb.BuildRequestWithTrailingSystemOverlay(sess, []string{"reflection brief"})

	for _, msg := range req.Messages {
		if msg.Role == "assistant" && len(msg.ToolCalls) == 1 && msg.ToolCalls[0].ID == "call_memory_stats" {
			if msg.ReasoningContent != "I need to inspect memory state before answering." {
				t.Fatalf("reasoning content = %q, want provider side-channel preserved", msg.ReasoningContent)
			}
			return
		}
	}
	t.Fatal("assistant tool-call message not found in reflection request")
}

func TestContextBuilder_TrailingOverlayPreservesWorkingMemory(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetSystemPrompt("base system prompt")
	cb.SetMemory("[Active Memory]\n\n[Working State]\n- Release focus: preserve durable continuity")
	cb.SetMemoryIndex("[Memory Index]\n- recall_memory(\"abc123\") release continuity note")

	sess := NewSession("ctx-overlay-memory", "agent-1", "TestBot")
	sess.AddUserMessage("continue from our prior release plan")
	sess.AddAssistantMessage("I will preserve the plan context.", nil)

	req := cb.BuildRequestWithTrailingSystemOverlay(sess, []string{"TOTOF reflection brief"})

	var memoryIdx, indexIdx, userIdx, overlayIdx = -1, -1, -1, -1
	for i, msg := range req.Messages {
		if msg.Role != "system" && msg.Role != "user" {
			continue
		}
		if strings.Contains(msg.Content, "[Working State]") {
			memoryIdx = i
		}
		if strings.Contains(msg.Content, "[Memory Index]") {
			indexIdx = i
		}
		if msg.Role == "user" && strings.Contains(msg.Content, "prior release plan") {
			userIdx = i
		}
		if msg.Role == "system" && msg.Content == "TOTOF reflection brief" {
			overlayIdx = i
		}
	}
	if memoryIdx < 0 {
		t.Fatal("trailing overlay request dropped active working memory (R-AGENT-202)")
	}
	if indexIdx < 0 {
		t.Fatal("trailing overlay request dropped memory index (R-AGENT-202)")
	}
	if userIdx < 0 {
		t.Fatal("trailing overlay request dropped conversation history")
	}
	if overlayIdx != len(req.Messages)-1 {
		t.Fatalf("overlay index = %d, want last index %d", overlayIdx, len(req.Messages)-1)
	}
	if memoryIdx >= userIdx || indexIdx >= userIdx || userIdx >= overlayIdx {
		t.Fatalf("unexpected order: memory=%d index=%d user=%d overlay=%d", memoryIdx, indexIdx, userIdx, overlayIdx)
	}
}

func TestContextBuilder_ReturnToOriginalTopicIncludesCurrentSessionTopicAnchor(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 8000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("base system prompt")

	sess := NewSession("ctx-topic-anchor", "agent-1", "TestBot")
	sess.AddUserMessageWithTopic("I want to think broadly about technical debt in Roboticus.", "topic-1")
	sess.AddAssistantMessageWithTopic("Consider maintainability, scalability, and tests.", nil, "topic-1")
	sess.AddUserMessageWithTopic("Narrow that to agent behavior and continuity.", "topic-2")
	sess.AddAssistantMessageWithTopic("The most important risk is losing context across turns.", nil, "topic-2")
	sess.AddUserMessageWithTopic("For this thread, call that narrowed concern continuity-under-interruption.", "topic-3")
	sess.AddAssistantMessageWithTopic("Continuity-under-interruption is the narrowed concern.", nil, "topic-3")
	sess.AddUserMessageWithTopic("Pause that topic and count markdown files under docs.", "topic-4")
	sess.AddAssistantMessageWithTopic("There are 63 markdown files under docs.", nil, "topic-4")
	sess.AddUserMessageWithTopic("By the way, explain ROVER in one sentence.", "topic-5")
	sess.AddAssistantMessageWithTopic("ROVER means Retrieve, Orient, Validate, Execute, Reflect.", nil, "topic-5")
	sess.AddUserMessageWithTopic("Return to the original topic. What did we narrow the Roboticus technical-debt discussion down to?", "topic-6")

	req := cb.BuildRequest(sess)
	joined := strings.ToLower(joinRequestMessages(req.Messages))
	if !strings.Contains(joined, "[current-session named narrowed topic] continuity-under-interruption") {
		t.Fatalf("request did not include named current-session topic anchor:\n%s", joined)
	}
	if !strings.Contains(joined, "this is the named answer to what the discussion narrowed to") {
		t.Fatalf("request did not label the anchor as a return-to-topic continuity hint:\n%s", joined)
	}
	if strings.Contains(joined, "[current-session topic anchor] by-the-way") {
		t.Fatalf("incidental side-topic anchor diluted the named concern:\n%s", joined)
	}
	if strings.Count(joined, "[current-session topic anchor]") > 3 {
		t.Fatalf("too many topic anchors injected:\n%s", joined)
	}
}

func joinRequestMessages(messages []llm.Message) string {
	var parts []string
	for _, msg := range messages {
		parts = append(parts, msg.Role+": "+msg.Content)
	}
	return strings.Join(parts, "\n")
}

func TestBuildRequest_InjectsToolCatalogBlockAndRefreshesFromSession(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetSystemPrompt("base system prompt")
	cb.SetToolCatalog("Tool catalog (call request_tools to load):\n- calendar_read — read calendar events")
	cb.SetTools([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	sess := NewSession("ctx-catalog-test", "agent-1", "TestBot")
	sess.AddUserMessage("what is on my calendar?")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "calendar_read"}},
	})

	req := cb.BuildRequest(sess)

	// Catalog must appear as a system message in req.Messages.
	catalogFound := false
	for _, msg := range req.Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "Tool catalog") && strings.Contains(msg.Content, "calendar_read — read calendar events") {
			catalogFound = true
			break
		}
	}
	if !catalogFound {
		t.Fatalf("tool catalog block not found in req.Messages; messages: %v", req.Messages)
	}

	// req.Tools must reflect the session's current selected set (recall_memory + calendar_read).
	toolNames := make(map[string]bool)
	for _, td := range req.Tools {
		toolNames[td.Function.Name] = true
	}
	if !toolNames["calendar_read"] {
		t.Fatalf("calendar_read not in req.Tools after session hydration; tools: %v", req.Tools)
	}
	if !toolNames["recall_memory"] {
		t.Fatalf("recall_memory not in req.Tools; tools: %v", req.Tools)
	}
}

func TestBuildRequest_TopicSummariesAreRelevanceCapped(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 4000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("base system prompt")

	sess := NewSession("ctx-topic-cap", "agent-1", "TestBot")
	var messages []llm.Message
	for i := 0; i < 24; i++ {
		tag := "noise"
		request := "discuss unrelated chat filler and social background"
		outcome := "unrelated outcome with no durable task evidence"
		if i == 3 {
			tag = "docs"
			request = "review architecture docs and count markdown files"
			outcome = "found 37 markdown files and architecture roadmap alignment notes"
		}
		messages = append(messages,
			llm.Message{Role: "user", Content: request, TopicTag: tag},
			llm.Message{Role: "assistant", Content: outcome, TopicTag: tag},
		)
	}
	messages = append(messages, llm.Message{
		Role:     "user",
		Content:  "return to the architecture docs topic and use the markdown count",
		TopicTag: "current",
	})
	sess.SetMessages(messages)

	req := cb.BuildRequest(sess)

	var summaries []llm.Message
	for _, msg := range req.Messages {
		if msg.ContextKind == llm.ContextKindTopicSummary {
			summaries = append(summaries, msg)
		}
	}
	if len(summaries) == 0 {
		t.Fatal("expected at least one relevant topic summary")
	}
	if len(summaries) >= 24 {
		t.Fatalf("topic summaries were not capped: got %d summaries", len(summaries))
	}
	joined := ""
	for _, summary := range summaries {
		joined += summary.Content + "\n"
	}
	if !strings.Contains(joined, "37 markdown files") {
		t.Fatalf("relevant older topic summary was dropped: %s", joined)
	}
	if strings.Count(joined, "unrelated outcome") > 12 {
		t.Fatalf("irrelevant summaries dominated selected context: %s", joined)
	}
}
