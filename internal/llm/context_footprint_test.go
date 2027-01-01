package llm

import (
	"strings"
	"testing"
)

func TestRequestContextFootprint_AttributesRequestCategoriesAndDetails(t *testing.T) {
	req := &Request{
		ContextBudget: 200,
		Messages: []Message{
			{Role: "system", Content: "system prompt", ContextKind: ContextKindSystem},
			{Role: "system", Content: "active memory", ContextKind: ContextKindMemory},
			{Role: "system", Content: "memory index", ContextKind: ContextKindMemoryIndex},
			{Role: "system", Content: "runtime note", ContextKind: ContextKindAmbient},
			{Role: "assistant", Content: "prior assistant turn", ContextKind: ContextKindHistory},
			{Role: "user", Content: "latest user request", ContextKind: ContextKindCurrentUser},
			{Role: "system", Content: "continue the pending action", ContextKind: ContextKindExecutionOverlay},
		},
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "read_file", Description: "Read a file"},
		}},
	}

	fp := RequestContextFootprint(req)

	for _, key := range []string{
		ContextKindSystem,
		ContextKindMemory,
		ContextKindMemoryIndex,
		ContextKindAmbient,
		ContextKindHistory,
		ContextKindCurrentUser,
		ContextKindExecutionOverlay,
		ContextKindTools,
		ContextKindUnused,
	} {
		if fp.Categories[key] <= 0 {
			t.Fatalf("category %q tokens = %d, want > 0; all=%v", key, fp.Categories[key], fp.Categories)
		}
		if len(fp.Details[key]) == 0 {
			t.Fatalf("category %q details missing", key)
		}
	}
	if fp.TokenBudget != 200 {
		t.Fatalf("TokenBudget = %d, want 200", fp.TokenBudget)
	}
	if fp.UsedTokens <= 0 {
		t.Fatalf("UsedTokens = %d, want > 0", fp.UsedTokens)
	}
	if fp.OverheadTokens != fp.UsedTokens-fp.Categories[ContextKindCurrentUser] {
		t.Fatalf("OverheadTokens = %d, want used-current_user", fp.OverheadTokens)
	}
	if got := fp.Details[ContextKindTools][0].Name; got != "read_file" {
		t.Fatalf("tool detail name = %q, want read_file", got)
	}
}

func TestRequestContextFootprint_SplitsSystemPromptSections(t *testing.T) {
	req := &Request{
		ContextBudget: 8000,
		Messages: []Message{{
			Role: "system",
			Content: strings.Join([]string{
				"You are Duncan, an autonomous AI agent with a concise operator-facing personality.",
				"",
				"## Immutable User-Agent Contract",
				"The agent MUST use current runtime evidence before answering.",
				"",
				"## Identity",
				"You are configured through OS.toml.",
				"",
				"## Voice Profile",
				"Use a concise pragmatic voice.",
				"",
				"## Tool Operations",
				"Use available tools when the task requires direct observation.",
				"",
				"## Active Skills",
				"### Skill 1 ghola",
				"### Skill 2 clean-architecture",
				"",
				"## Runtime Context",
				"The current workspace is /Users/operator/code/roboticus.",
				"",
				"## Inspection Target",
				"Review architecture documents against implementation files.",
			}, "\n"),
			ContextKind: ContextKindSystem,
		}},
	}

	fp := RequestContextFootprint(req)
	details := fp.Details[ContextKindSystem]
	if len(details) < 5 {
		t.Fatalf("system details len = %d, want split sections; details=%v", len(details), details)
	}
	for _, want := range []string{
		"Agent Header",
		"FIRMWARE: Immutable User-Agent Contract",
		"OS: Identity",
		"OS: Voice Profile",
		"Tool Use Rules",
		"Active Skills",
		"Runtime Context",
		"Inspection Target",
	} {
		if !hasFootprintDetail(details, want) {
			t.Fatalf("system details missing %q; details=%v", want, details)
		}
	}
	if fp.Categories[ContextKindSystem] <= 0 {
		t.Fatalf("system category tokens = %d, want > 0", fp.Categories[ContextKindSystem])
	}
	for _, detail := range details {
		if strings.HasPrefix(detail.Name, "Skill ") {
			t.Fatalf("skill subheading split into separate system detail: %v", detail)
		}
	}
}

func hasFootprintDetail(details []ContextFootprintDetail, name string) bool {
	for _, detail := range details {
		if detail.Name == name && detail.Tokens > 0 {
			return true
		}
	}
	return false
}
