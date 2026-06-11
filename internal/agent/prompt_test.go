package agent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"roboticus/internal/core"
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

func TestBuildSystemPrompt_SignedContainsBoundaryMarkers(t *testing.T) {
	cfg := PromptConfig{
		AgentName:   "TestBot",
		Firmware:    "Platform rules.",
		BoundaryKey: []byte("test-secret-key"),
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "[BOUNDARY:") {
		t.Error("signed prompt should contain [BOUNDARY:...] markers")
	}
	// Should have one boundary per section. With AgentName + Firmware + Runtime +
	// ToolUse + Safety = 5 sections.
	count := strings.Count(prompt, "[BOUNDARY:")
	if count < 3 {
		t.Errorf("expected at least 3 boundary markers, got %d", count)
	}
}

func TestBuildSystemPrompt_UnsignedHasNoMarkers(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "TestBot",
		Firmware:  "Rules.",
	}
	prompt := BuildSystemPrompt(cfg)
	if strings.Contains(prompt, "[BOUNDARY:") {
		t.Error("unsigned prompt (nil key) should not contain boundary markers")
	}
}

func TestBuildSystemPrompt_EmptyKeyNoMarkers(t *testing.T) {
	cfg := PromptConfig{
		AgentName:   "TestBot",
		BoundaryKey: []byte{},
	}
	prompt := BuildSystemPrompt(cfg)
	if strings.Contains(prompt, "[BOUNDARY:") {
		t.Error("empty key should not produce boundary markers")
	}
}

func TestBuildSystemPrompt_OperationalIntrospectionBlock(t *testing.T) {
	// L1 (default) uses compact introspection.
	cfg := PromptConfig{
		AgentName: "Bot",
		ToolNames: []string{"search", "read_file", "shell"},
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Introspection") {
		t.Error("should contain introspection block")
	}
	if !strings.Contains(prompt, "For code audits, inspect source/docs/tests/config before `.git`") {
		t.Error("compact introspection should prioritize implementation evidence for code audits")
	}

	// L2+ uses full introspection with a compact tool-surface hint.
	cfg.BudgetTier = 2
	prompt = BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Operational Introspection") {
		t.Error("L2 should contain full operational introspection block")
	}
	if !strings.Contains(prompt, "3 selected tool(s) as structured definitions") {
		t.Error("L2 should expose selected tool count without a verbose roster")
	}
	if strings.Contains(prompt, "search, read_file, shell") {
		t.Error("L2 should not list selected tool names as prompt roster text")
	}
	if !strings.Contains(prompt, "use that first") {
		t.Error("L2 should treat injected current-turn evidence as the first memory authority")
	}
	if !strings.Contains(prompt, "effective path constraints") {
		t.Error("introspection should reference effective path constraints instead of vague policy")
	}
	if !strings.Contains(prompt, "For code audits, inspect source, documentation, tests, and configuration before version-control metadata") {
		t.Fatal("full introspection should prioritize implementation evidence for code audits")
	}
	if strings.Contains(prompt, "ALWAYS call `recall_memory` to search — even if injected memories are present") {
		t.Error("L2 should not instruct unconditional memory re-search when injected evidence exists")
	}
}

func TestBuildSystemPrompt_RuntimeMetadataBlock(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "Bot",
		Model:     "gpt-4",
		Workspace: "/home/user/project",
		Version:   "0.11.4",
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Runtime Context") {
		t.Error("should contain runtime context block")
	}
	if !strings.Contains(prompt, "gpt-4") {
		t.Error("should contain model name in runtime context")
	}
	if !strings.Contains(prompt, "/home/user/project") {
		t.Error("should contain workspace in runtime context")
	}
}

func TestBuildSystemPrompt_InspectionTargetSummary(t *testing.T) {
	cfg := PromptConfig{
		AgentName:        "Bot",
		InspectionTarget: "This turn is a filesystem inspection request. Resolved target path: /Users/jmachen/Desktop/My Vault. Inspect this target directly with list_directory before answering.",
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Inspection Target") {
		t.Fatal("prompt should include inspection target block")
	}
	if !strings.Contains(prompt, "/Users/jmachen/Desktop/My Vault") {
		t.Fatal("prompt should include resolved inspection target path")
	}
}

func TestBuildSystemPrompt_DestinationTargetSummary(t *testing.T) {
	cfg := PromptConfig{
		AgentName:         "Bot",
		ToolNames:         []string{"write_file", "get_runtime_context"},
		DestinationTarget: "This turn requests authoring into the allowlisted destination root /Users/jmachen/Desktop/My Vault. This path is writable. Because it is not the configured default Obsidian vault, use write_file with an absolute path under this root.",
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Destination Target") {
		t.Fatal("prompt should include destination target block")
	}
	if !strings.Contains(prompt, "/Users/jmachen/Desktop/My Vault") {
		t.Fatal("prompt should include resolved destination path")
	}
	if !strings.Contains(prompt, "`write_file` and `edit_file` may target") {
		t.Fatal("prompt should advertise absolute-allowed write surface")
	}
}

func TestBuildSystemPrompt_FocusedAnalysisAuthoringContract(t *testing.T) {
	cfg := PromptConfig{
		AgentName:         "Bot",
		ToolProfile:       "focused_analysis_authoring",
		ToolNames:         []string{"inventory_projects", "bash", "write_file", "list_directory"},
		InspectionTarget:  "Resolved target path: /Users/jmachen/code",
		DestinationTarget: "Resolved destination root: /Users/jmachen/Desktop/My Vault",
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Analysis + Authoring Contract") {
		t.Fatal("prompt should include focused analysis+authoring contract")
	}
	if !strings.Contains(prompt, "Do not fill required columns with `--`, `Unknown`, or placeholders") {
		t.Fatal("prompt should forbid placeholder-heavy incomplete reports")
	}
	if !strings.Contains(prompt, "Prefer `inventory_projects` for project-root reports") {
		t.Fatal("prompt should prefer the first-class project inventory tool")
	}
	if !strings.Contains(prompt, "Use `bash` when filesystem or git metadata is most naturally derived from shell commands.") {
		t.Fatal("prompt should guide bash usage for metadata-heavy analysis turns")
	}
	if !strings.Contains(prompt, "prefer one structured `bash` inventory pass over repeated extension-specific globbing") {
		t.Fatal("prompt should discourage extension-globbing heuristics on project reports")
	}
	if !strings.Contains(prompt, "treat the immediate child directories of the inspection target as candidate project roots") {
		t.Fatal("prompt should steer project-directory reports toward immediate child project roots")
	}
}

func TestBuildSystemPrompt_FocusedSourceCodeContract(t *testing.T) {
	cfg := PromptConfig{
		AgentName:        "Bot",
		ToolProfile:      "focused_source_code",
		InspectionTarget: "This turn requests source-backed code work in the current repository root /Users/jmachen/code/roboticus-v1.0.8-verifier.",
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Source-Backed Code Contract") {
		t.Fatal("prompt should include source-backed code contract")
	}
	if !strings.Contains(prompt, "Prefer list_directory, glob_files, and read_file") {
		t.Fatal("prompt should steer source-backed code turns toward authoritative source reads")
	}
	if !strings.Contains(prompt, "Do not stop after locating files") {
		t.Fatal("prompt should forbid partial locate-only completion on multi-step code reviews")
	}
	if !strings.Contains(prompt, "at least one representative implementation artifact") {
		t.Fatal("prompt should require code-side evidence for architecture alignment reviews")
	}
	if !strings.Contains(prompt, "Do not broaden the search to parent code directories") {
		t.Fatal("prompt should discourage broad parent-directory inventory")
	}
	if !strings.Contains(prompt, "Do not inspect `.git`, generated artifacts, caches, tool state, or hidden integration directories first") {
		t.Fatal("prompt should prevent code audits from starting with repository/tooling state")
	}
}

func TestBuildSystemPrompt_OmitsBashGuidanceWhenBashIsNotSelected(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "Bot",
		ToolNames: []string{"read_file", "write_file", "get_runtime_context"},
	}
	prompt := BuildSystemPrompt(cfg)
	if strings.Contains(prompt, "`bash` executes in the workspace root") {
		t.Error("should not mention bash runtime guidance when bash is not selected")
	}
	if strings.Contains(prompt, "real shell access") {
		t.Error("should not claim shell access when bash is not selected")
	}
	if !strings.Contains(prompt, "attribute it to the tool that produced it") {
		t.Error("should include generic tool attribution guidance when bash is not selected")
	}
}

func TestBuildSystemPrompt_BashGuidanceUsesEffectivePathConstraints(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "Bot",
		ToolNames: []string{"bash", "get_runtime_context"},
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "effective path constraints") {
		t.Fatalf("prompt should mention effective path constraints, got %q", prompt)
	}
	if strings.Contains(prompt, "allowed paths and security policy") {
		t.Fatalf("prompt should not overclaim security policy visibility, got %q", prompt)
	}
}

func TestBuildSystemPrompt_ToolBlockUsesCompactCapabilityHint(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "Bot",
		ToolNames: []string{"echo", "web_search"},
		ToolDescs: [][2]string{
			{"echo", "Echo a string back"},
			{"web_search", "Search the web"},
		},
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "This request includes 2 selected runtime tool(s)") {
		t.Fatal("tool block should include compact selected-tool count")
	}
	if !strings.Contains(prompt, "Tool names and schemas are attached to this request as structured tool definitions") {
		t.Fatal("tool block should point to structured tool definitions")
	}
	if strings.Contains(prompt, "### Available Tools") {
		t.Fatal("tool block should not render verbose available-tools roster")
	}
	if strings.Contains(prompt, "Echo a string back") || strings.Contains(prompt, "Search the web") {
		t.Fatal("tool block should not restate selected tool descriptions")
	}
}

func TestBuildSystemPrompt_ObsidianDirective_Enabled(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "Bot",
		Obsidian: &core.ObsidianConfig{
			Enabled:   true,
			VaultPath: "/home/user/vault",
		},
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "Obsidian Integration") {
		t.Error("should contain Obsidian directive when enabled")
	}
	if !strings.Contains(prompt, "/home/user/vault") {
		t.Error("should contain vault path")
	}
	if !strings.Contains(prompt, "obsidian_write") {
		t.Error("should mention the explicit obsidian_write tool")
	}
	if !strings.Contains(prompt, "vault_path") {
		t.Error("should explain explicit vault_path handling")
	}
}

func TestBuildSystemPrompt_ObsidianDirective_Disabled(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "Bot",
		Obsidian: &core.ObsidianConfig{
			Enabled:   false,
			VaultPath: "/home/user/vault",
		},
	}
	prompt := BuildSystemPrompt(cfg)
	if strings.Contains(prompt, "Obsidian Integration") {
		t.Error("should not contain Obsidian directive when disabled")
	}
}

func TestBuildSystemPrompt_ObsidianDirective_Nil(t *testing.T) {
	cfg := PromptConfig{AgentName: "Bot"}
	prompt := BuildSystemPrompt(cfg)
	if strings.Contains(prompt, "Obsidian Integration") {
		t.Error("should not contain Obsidian directive when nil")
	}
}

func TestSignBoundary_Deterministic(t *testing.T) {
	key := []byte("determinism-key")
	content := "Hello, world!"
	a := signBoundary(key, content)
	b := signBoundary(key, content)
	if a != b {
		t.Errorf("signBoundary should be deterministic: %q != %q", a, b)
	}
	// Verify format.
	if !strings.HasPrefix(a, "[BOUNDARY:") || !strings.HasSuffix(a, "]") {
		t.Errorf("unexpected format: %q", a)
	}
	// Verify the hex inside is a valid HMAC-SHA256 (64 hex chars).
	inner := a[len("[BOUNDARY:") : len(a)-1]
	if len(inner) != 64 {
		t.Errorf("expected 64 hex chars, got %d", len(inner))
	}
	decoded, err := hex.DecodeString(inner)
	if err != nil {
		t.Fatalf("hex decode failed: %v", err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(content))
	expected := mac.Sum(nil)
	if !hmac.Equal(decoded, expected) {
		t.Error("HMAC mismatch in signBoundary output")
	}
}
