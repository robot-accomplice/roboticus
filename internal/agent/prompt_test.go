package agent

import (
	"strings"
	"testing"
)

func TestBuildSystemPrompt_ContainsAgentName(t *testing.T) {
	cfg := PromptConfig{AgentName: "Roboticus"}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Roboticus") {
		t.Error("should contain agent name")
	}
}

func TestBuildSystemPrompt_FirmwareAlwaysPresentAndFirst(t *testing.T) {
	cfg := PromptConfig{AgentName: "Roboticus"}
	prompt := BuildSystemPrompt(cfg)

	if !strings.HasPrefix(prompt, "## Immutable User-Agent Contract\n") {
		t.Fatalf("system prompt should start with FIRMWARE contract, got prefix %q", prompt[:min(len(prompt), 80)])
	}
	if !strings.Contains(prompt, "MUST: Preserve user trust") {
		t.Fatal("system prompt should include default FIRMWARE contract when custom firmware is absent")
	}
	if strings.Index(prompt, "## Immutable User-Agent Contract") > strings.Index(prompt, "You are Roboticus") {
		t.Fatal("FIRMWARE contract should precede agent header")
	}
}

func TestBuildSystemPrompt_ExplainsToolCatalogHydration(t *testing.T) {
	// Intent: the model must be told that catalog tools aren't directly callable
	// until hydrated via request_tools, and that memory recall is always available.
	cfg := PromptConfig{AgentName: "Roboticus", ToolNames: []string{"recall_memory"}}
	prompt := BuildSystemPrompt(cfg)
	low := strings.ToLower(prompt)
	if !strings.Contains(low, "request_tools") || !strings.Contains(low, "catalog") {
		t.Fatal("tool-use guidance must explain hydrating catalog tools via request_tools")
	}
}

func TestBuildSystemPrompt_ContainsConfiguredAccessSnapshot(t *testing.T) {
	// Intent: when the runtime has authoritative configured-access facts for the
	// turn, those facts must reach the MODEL as grounding so the model answers
	// access questions truthfully in its own voice. This is the grounding that
	// replaces the removed ConfiguredAccessShortcut: without it, removing the
	// shortcut would regress to capability confabulation (prod issue #5).
	const facts = "- calendar: configured=false, enabled=false"
	cfg := PromptConfig{AgentName: "Roboticus", ConfiguredAccessSummary: facts}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Configured Access") {
		t.Error("configured-access snapshot should be injected under its own section header")
	}
	if !strings.Contains(prompt, facts) {
		t.Error("model prompt must carry the authoritative configured-access facts")
	}
}

func TestBuildSystemPrompt_ContainsActiveSkillGuidance(t *testing.T) {
	// Intent: when an instruction skill matches the turn, its body must reach the
	// MODEL as steering grounding (so the model produces the answer informed by the
	// skill) rather than being returned verbatim as the user-facing reply. This is
	// the design north-star: the framework preserves the model's cognition; skill
	// guidance grounds the model, it never speaks for it. (ghola Iran regression.)
	const guidance = "Use ghola to make HTTP requests from the command line."
	cfg := PromptConfig{AgentName: "Roboticus", SkillGuidance: guidance}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Active Skill Guidance") {
		t.Error("active skill guidance should be injected under its own section header")
	}
	if !strings.Contains(prompt, guidance) {
		t.Error("model prompt must carry the matched instruction skill's body as steering")
	}
}

func TestBuildSystemPrompt_OmitsActiveSkillGuidanceWhenUnset(t *testing.T) {
	cfg := PromptConfig{AgentName: "Roboticus"}
	prompt := BuildSystemPrompt(cfg)
	if strings.Contains(prompt, "## Active Skill Guidance") {
		t.Error("active skill guidance section must be absent when no skill guidance is set")
	}
}

func TestBuildSystemPrompt_OnboardingGuidance(t *testing.T) {
	// Intent: the one-time onboarding nudge reaches the MODEL as steering (so it can
	// proactively offer a hardware-suitable local model), under its own section, and
	// is absent when unset.
	const guidance = "Offer to switch to a more capable local model with set_local_model."
	prompt := BuildSystemPrompt(PromptConfig{AgentName: "Roboticus", OnboardingGuidance: guidance})
	if !strings.Contains(prompt, "## Onboarding") {
		t.Error("onboarding guidance should be injected under its own section header")
	}
	if !strings.Contains(prompt, guidance) {
		t.Error("model prompt must carry the onboarding nudge as steering")
	}
	if strings.Contains(BuildSystemPrompt(PromptConfig{AgentName: "Roboticus"}), "## Onboarding") {
		t.Error("onboarding section must be absent when unset")
	}
}

func TestBuildSystemPrompt_ContainsPreviouslyFailedSources(t *testing.T) {
	// Intent: a web source that already failed permanently in earlier turns must
	// reach the MODEL as grounding so it stops re-attempting the dead URL and can
	// pivot. Without this hint the per-turn loop is the only line of defense and
	// the model never learns the source is futile.
	const hint = "Failed sources: https://www.meteoswiss.admin.ch/meyrin.html"
	cfg := PromptConfig{AgentName: "Roboticus", FailedSources: hint}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Previously Failed Sources") {
		t.Error("previously-failed-sources hint should be injected under its own section header")
	}
	if !strings.Contains(prompt, hint) {
		t.Error("model prompt must carry the previously-failed-sources hint")
	}
}

func TestBuildSystemPrompt_ContainsVersion(t *testing.T) {
	cfg := PromptConfig{AgentName: "Bot", Version: "1.0.0"}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "1.0.0") {
		t.Error("should contain version")
	}
}

func TestBuildSystemPrompt_ContainsFirmware(t *testing.T) {
	cfg := PromptConfig{AgentName: "Bot", Firmware: "Custom firmware text."}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Custom firmware text") {
		t.Error("should contain firmware")
	}
}

func TestBuildSystemPrompt_FirmwarePrecedesAgentHeaderAndIdentity(t *testing.T) {
	cfg := PromptConfig{
		AgentName:   "Bot",
		Firmware:    "The agent MUST preserve user trust.",
		Personality: "Friendly and helpful.",
	}
	prompt := BuildSystemPrompt(cfg)

	firmwareIdx := strings.Index(prompt, "## Immutable User-Agent Contract")
	headerIdx := strings.Index(prompt, "You are Bot, an autonomous AI agent.")
	identityIdx := strings.Index(prompt, "## Identity")
	if firmwareIdx < 0 {
		t.Fatal("system prompt missing immutable user-agent contract section")
	}
	if headerIdx < 0 {
		t.Fatal("system prompt missing agent header")
	}
	if identityIdx < 0 {
		t.Fatal("system prompt missing identity section")
	}
	if firmwareIdx >= headerIdx || headerIdx >= identityIdx {
		t.Fatalf("system prompt order = firmware:%d header:%d identity:%d, want firmware before header before identity", firmwareIdx, headerIdx, identityIdx)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestBuildSystemPrompt_ContainsPersonality(t *testing.T) {
	cfg := PromptConfig{AgentName: "Bot", Personality: "Friendly and helpful."}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Friendly and helpful") {
		t.Error("should contain personality")
	}
}

func TestBuildSystemPrompt_SubagentOmitsPersonalityOperatorAndDirectives(t *testing.T) {
	cfg := PromptConfig{
		AgentName:   "Bot",
		Personality: "Friendly and helpful.",
		Operator:    "Operator prefers dry humor.",
		Directives:  "Optimize for operator rapport.",
		IsSubagent:  true,
	}
	prompt := BuildSystemPrompt(cfg)
	if strings.Contains(prompt, "## Identity") {
		t.Fatal("subagent prompt should not contain identity block")
	}
	if strings.Contains(prompt, "## Operator Context") {
		t.Fatal("subagent prompt should not contain operator context block")
	}
	if strings.Contains(prompt, "## Active Directives") {
		t.Fatal("subagent prompt should not contain active directives block")
	}
	if !strings.Contains(prompt, "specialist subagent") {
		t.Fatal("subagent prompt should contain orchestration block")
	}
	if !strings.Contains(prompt, "Report upward to the orchestrator layer, never directly to the operator") {
		t.Fatal("subagent prompt should enforce orchestrator-only reporting")
	}
	if !strings.Contains(prompt, "only claim completion when backed by concrete tool output") {
		t.Fatal("subagent prompt should require proof-backed completion claims")
	}
	if !strings.Contains(prompt, "Separate completed work, evidence, and remaining gaps or uncertainty") {
		t.Fatal("subagent prompt should require explicit evidence and gap reporting")
	}
	if strings.Contains(prompt, "ROVER means Retrieve") {
		t.Fatal("subagent prompt should omit orchestrator framework vocabulary unless explicitly required")
	}
}

func TestBuildSystemPrompt_FrameworkVocabulary(t *testing.T) {
	prompt := BuildSystemPrompt(PromptConfig{AgentName: "Bot"})
	if !strings.Contains(prompt, "ROVER means Retrieve, Orient, Validate, Execute, Reflect") {
		t.Fatal("prompt should include compact ROVER vocabulary")
	}
	if !strings.Contains(prompt, "evaluable quality is at least 0.50") {
		t.Fatal("prompt should include benchmark pass-floor vocabulary")
	}
}

func TestBuildSystemPrompt_ToolUseBlockRejectsPseudoToolMarkup(t *testing.T) {
	prompt := BuildSystemPrompt(PromptConfig{
		AgentName: "Bot",
		ToolNames: []string{
			"query_table",
		},
		ToolDescs: [][2]string{
			{"query_table", "Query a database table."},
		},
	})
	if !strings.Contains(prompt, `{"tool_call": {"name": "<tool-name>", "params": {<parameters>}}}`) {
		t.Fatal("tool-use block should still document the exact supported text fallback")
	}
	for _, expected := range []string{
		"Never invent alternate tool markup",
		"<function_calls>",
		"<invoke>",
		"Action:",
		"final answer",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("tool-use block missing pseudo-tool prevention %q", expected)
		}
	}
}

func TestBuildSystemPrompt_ProofObligations(t *testing.T) {
	prompt := BuildSystemPrompt(PromptConfig{
		AgentName:        "Bot",
		ProofObligations: "Final answer must use observed web-read evidence.",
	})
	if !strings.Contains(prompt, "## Turn Proof Obligations") {
		t.Fatal("system prompt should include turn proof obligations")
	}
	if !strings.Contains(prompt, "Final answer must use observed web-read evidence.") {
		t.Fatal("system prompt should include configured proof-obligation details")
	}
}

func TestBuildSystemPrompt_Empty(t *testing.T) {
	cfg := PromptConfig{}
	prompt := BuildSystemPrompt(cfg)
	if prompt == "" {
		t.Error("should produce non-empty prompt even with empty config")
	}
}
