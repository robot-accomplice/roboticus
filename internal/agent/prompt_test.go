package agent

import (
	"strings"
	"testing"
)

func TestBuildSystemPrompt_ContainsAgentName(t *testing.T) {
	cfg := PromptConfig{AgentName: "Kopos"}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Kopos") {
		t.Error("should contain agent name")
	}
}

// The STABLE prompt part must be byte-identical when only DYNAMIC content changes, so the
// daemon's HMAC-wrapped stable prefix stays byte-identical across turns and the llama.cpp KV
// cache reuses it (the prefix-cache responsiveness fix: wrapping the whole prompt made the
// byte-0 HMAC vary every turn because it signed the volatile tail). Verified with AND without
// a boundary key (the signed per-section markers on stable sections must also be stable).
func TestBuildSystemPromptParts_StablePrefixByteStableAcrossDynamicChange(t *testing.T) {
	base := PromptConfig{AgentName: "Kopos", ToolNames: []string{"recall_memory"}}
	cfgA, cfgB := base, base
	cfgA.CapabilitySummary, cfgA.ProofObligations = "capability snapshot A", "prove alpha"
	cfgB.CapabilitySummary, cfgB.ProofObligations = "capability snapshot B totally different", "prove beta gamma delta"

	stableA, dynamicA := BuildSystemPromptParts(cfgA)
	stableB, dynamicB := BuildSystemPromptParts(cfgB)

	if stableA != stableB {
		t.Fatalf("stable prefix must be byte-identical when only dynamic content changes (prefix-cache fix); it differed")
	}
	if dynamicA == dynamicB {
		t.Fatalf("dynamic tail must reflect the changed dynamic content; it was identical")
	}
	if strings.Contains(stableA, "capability snapshot A") {
		t.Errorf("dynamic capability snapshot leaked into the stable prefix (would poison the cache)")
	}
	if !strings.Contains(dynamicA, "capability snapshot A") {
		t.Errorf("capability snapshot must be in the dynamic tail")
	}

	// With a boundary key, the signed per-section markers on the stable sections must ALSO be
	// stable (same key + same stable content), so the daemon's TagContent(stable) is byte-identical.
	key := []byte("test-boundary-key-0123456789abcdef")
	cfgA.BoundaryKey, cfgB.BoundaryKey = key, key
	kStableA, _ := BuildSystemPromptParts(cfgA)
	kStableB, _ := BuildSystemPromptParts(cfgB)
	if kStableA != kStableB {
		t.Fatalf("with a boundary key, the signed stable prefix must still be byte-identical across a dynamic change")
	}
}

func TestBuildSystemPrompt_FirmwareAlwaysPresentAndFirst(t *testing.T) {
	cfg := PromptConfig{AgentName: "Kopos"}
	prompt := BuildSystemPrompt(cfg)

	if !strings.HasPrefix(prompt, "## Immutable User-Agent Contract\n") {
		t.Fatalf("system prompt should start with FIRMWARE contract, got prefix %q", prompt[:min(len(prompt), 80)])
	}
	if !strings.Contains(prompt, "MUST: Preserve user trust") {
		t.Fatal("system prompt should include default FIRMWARE contract when custom firmware is absent")
	}
	if strings.Index(prompt, "## Immutable User-Agent Contract") > strings.Index(prompt, "You are Kopos") {
		t.Fatal("FIRMWARE contract should precede agent header")
	}
}

func TestBuildSystemPrompt_ExplainsToolCatalogHydration(t *testing.T) {
	// Intent: the model must be told that catalog tools aren't directly callable
	// until hydrated via request_tools, and that memory recall is always available.
	cfg := PromptConfig{AgentName: "Kopos", ToolNames: []string{"recall_memory"}}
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
	cfg := PromptConfig{AgentName: "Kopos", ConfiguredAccessSummary: facts}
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
	cfg := PromptConfig{AgentName: "Kopos", SkillGuidance: guidance}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Active Skill Guidance") {
		t.Error("active skill guidance should be injected under its own section header")
	}
	if !strings.Contains(prompt, guidance) {
		t.Error("model prompt must carry the matched instruction skill's body as steering")
	}
}

func TestBuildSystemPrompt_OmitsActiveSkillGuidanceWhenUnset(t *testing.T) {
	cfg := PromptConfig{AgentName: "Kopos"}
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
	prompt := BuildSystemPrompt(PromptConfig{AgentName: "Kopos", OnboardingGuidance: guidance})
	if !strings.Contains(prompt, "## Onboarding") {
		t.Error("onboarding guidance should be injected under its own section header")
	}
	if !strings.Contains(prompt, guidance) {
		t.Error("model prompt must carry the onboarding nudge as steering")
	}
	if strings.Contains(BuildSystemPrompt(PromptConfig{AgentName: "Kopos"}), "## Onboarding") {
		t.Error("onboarding section must be absent when unset")
	}
}

func TestBuildSystemPrompt_ContainsPreviouslyFailedSources(t *testing.T) {
	// Intent: a web source that already failed permanently in earlier turns must
	// reach the MODEL as grounding so it stops re-attempting the dead URL and can
	// pivot. Without this hint the per-turn loop is the only line of defense and
	// the model never learns the source is futile.
	const hint = "Failed sources: https://www.meteoswiss.admin.ch/springfield.html"
	cfg := PromptConfig{AgentName: "Kopos", FailedSources: hint}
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

// TestBuildSystemPrompt_StablePrefixBeforeDynamicTail pins the KV-cache prefix
// contract: every per-turn-STABLE section must appear before every per-turn-
// DYNAMIC section. llama-server (and any prefix-caching backend) reuses the
// longest common prompt prefix across consecutive turns and re-prefills from the
// first divergent token; a representative measurement on the bundled chat host
// showed a ~3900-token stable prefix reused in ~58ms vs a ~11s full re-prefill
// when a single per-turn token was injected at the START. So if any dynamic block
// (local time, selected-tool count, turn-targeted grounding) leaks back into the
// stable prefix, the cache is defeated and every turn pays full prefill. This
// test fails loudly on that regression.
func TestBuildSystemPrompt_StablePrefixBeforeDynamicTail(t *testing.T) {
	// Populate every conditional section so all of them render.
	cfg := PromptConfig{
		AgentName:               "Bot",
		Personality:             "Stable identity text.",
		Operator:                "Operator context.",
		Directives:              "Active directive.",
		Skills:                  []string{"alpha"},
		SkillDescriptions:       map[string]string{"alpha": "alpha skill"},
		Version:                 "9.9.9",
		Model:                   "test-model",
		Workspace:               "/tmp/ws",
		ToolNames:               []string{"search", "read_file", "bash", "write_file"},
		ToolDescs:               [][2]string{{"search", "s"}, {"read_file", "r"}},
		BoundaryKey:             []byte("k"),
		BudgetTier:              0, // L0 -> explicit Safety block in the stable prefix
		ProofObligations:        "Ground the answer.",
		CapabilitySummary:       "cap snapshot",
		ConfiguredAccessSummary: "configured access facts",
		SkillGuidance:           "skill steering",
		OnboardingGuidance:      "onboarding nudge",
		InspectionTarget:        "/tmp/target",
		FailedSources:           "http://failed.example",
		DestinationTarget:       "/tmp/dest",
		ToolProfile:             "focused_source_code",
	}
	prompt := BuildSystemPrompt(cfg)

	// Stable-prefix section headers (byte-identical across turns for this agent).
	stable := []string{
		"## Immutable User-Agent Contract",
		"## Identity",
		"## Active Skills",
		"## Framework Vocabulary",
		"## Tool Use",
		"## Introspection", // matches both "## Introspection" and "## Operational Introspection"
		"## Safety",
		"## Trust Boundaries",
	}
	// Dynamic-tail section headers (per-turn-varying).
	dynamic := []string{
		"## Selected Tools",
		"## Turn Proof Obligations",
		"## Capability Snapshot",
		"## Configured Access",
		"## Active Skill Guidance",
		"## Onboarding",
		"## Inspection Target",
		"## Previously Failed Sources",
		"## Destination Target",
		"## Source-Backed Code Contract",
		"## Runtime Context", // carries the per-turn local time
	}

	// The latest stable section must come before the earliest dynamic section.
	lastStable := -1
	for _, h := range stable {
		idx := strings.Index(prompt, h)
		if idx < 0 {
			t.Fatalf("expected stable section %q to be present", h)
		}
		if idx > lastStable {
			lastStable = idx
		}
	}
	firstDynamic := len(prompt)
	for _, h := range dynamic {
		idx := strings.Index(prompt, h)
		if idx < 0 {
			t.Fatalf("expected dynamic section %q to be present", h)
		}
		if idx < firstDynamic {
			firstDynamic = idx
		}
	}
	if lastStable >= firstDynamic {
		t.Fatalf("KV-cache prefix regression: a dynamic section (at byte %d) precedes a stable section (latest at byte %d); all per-turn dynamic content must be in the tail", firstDynamic, lastStable)
	}

	// The per-turn local time must NOT appear before any stable section — the
	// sharpest single cache-breaker. Assert it lands in the dynamic tail.
	if ltIdx := strings.Index(prompt, "- Local time:"); ltIdx < 0 || ltIdx < lastStable {
		t.Fatalf("local time must be in the dynamic tail (after the stable prefix); got index %d, lastStable %d", ltIdx, lastStable)
	}
}

// A granted documentation passage reaches the model in the DYNAMIC grounding: it varies per turn,
// so it must stay out of the byte-stable prefix, and the dynamic block sits just before the user
// turn, the position the replay measured (8/8 with the passage there, recorded turn 37a38163).
func TestDynamicSections_CarryTheProductKnowledgePassage(t *testing.T) {
	const passage = "[Source-backed Kopos documentation, docs/wiki/Local-Models-And-Hosting.md]\n... default pass floor of `0.50` (marker-7f3a) ..."
	sections := strings.Join(buildDynamicTargetedSections(PromptConfig{AgentName: "Kopos", ProductKnowledgeGrounding: passage}), "\n")
	if !strings.Contains(sections, passage) {
		t.Fatalf("the granted passage is not in the dynamic grounding:\n%s", sections)
	}
	if stable, _ := BuildSystemPromptParts(PromptConfig{AgentName: "Kopos", ProductKnowledgeGrounding: passage}); strings.Contains(stable, "marker-7f3a") {
		t.Fatal("the per-turn passage leaked into the stable prefix")
	}
}
