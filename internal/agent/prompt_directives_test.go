// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"roboticus/internal/core"
)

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
	// The per-turn selected-tool count now lives in the dynamic-tail
	// "## Selected Tools" block (moved out of the introspection prose so that
	// block stays byte-stable for the KV-cache prefix). The intent is unchanged:
	// the model is told the count, without a verbose roster.
	if !strings.Contains(prompt, "## Selected Tools") ||
		!strings.Contains(prompt, "3 selected runtime tool(s) as structured definitions") {
		t.Error("L2 should expose the selected tool count via the dynamic Selected Tools block, without a verbose roster")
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
		InspectionTarget: "This turn is a filesystem inspection request. Resolved target path: /Users/operator/Desktop/My Vault. Inspect this target directly with list_directory before answering.",
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Inspection Target") {
		t.Fatal("prompt should include inspection target block")
	}
	if !strings.Contains(prompt, "/Users/operator/Desktop/My Vault") {
		t.Fatal("prompt should include resolved inspection target path")
	}
}

func TestBuildSystemPrompt_DestinationTargetSummary(t *testing.T) {
	cfg := PromptConfig{
		AgentName:         "Bot",
		ToolNames:         []string{"write_file", "get_runtime_context"},
		DestinationTarget: "This turn requests authoring into the allowlisted destination root /Users/operator/Desktop/My Vault. This path is writable. Because it is not the configured default Obsidian vault, use write_file with an absolute path under this root.",
	}
	prompt := BuildSystemPrompt(cfg)
	if !strings.Contains(prompt, "## Destination Target") {
		t.Fatal("prompt should include destination target block")
	}
	if !strings.Contains(prompt, "/Users/operator/Desktop/My Vault") {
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
		InspectionTarget:  "Resolved target path: /Users/operator/code",
		DestinationTarget: "Resolved destination root: /Users/operator/Desktop/My Vault",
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
		InspectionTarget: "This turn requests source-backed code work in the current repository root /Users/operator/code/roboticus-v1.0.8-verifier.",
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
	// The compact count moved to the dynamic-tail "## Selected Tools" block to
	// keep the tool-use prose byte-stable for the KV-cache prefix. Still a compact
	// count, never a verbose roster.
	if !strings.Contains(prompt, "## Selected Tools") ||
		!strings.Contains(prompt, "2 selected runtime tool(s) as structured definitions") {
		t.Fatal("prompt should include the compact selected-tool count via the dynamic Selected Tools block")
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

// The agent must know whether it can see a photo before the operator sends one (live instance,
// 2026-12-08), so the runtime fact is part of its Runtime Context.
func TestBuildSystemPrompt_StatesImageSupport(t *testing.T) {
	_, dynamic := BuildSystemPromptParts(PromptConfig{Model: "llama-cpp/qwen", ImageSupport: "none"})
	if !strings.Contains(dynamic, "- Images: you cannot see images") {
		t.Fatalf("Runtime Context must state that the model cannot see images; got:\n%s", dynamic)
	}
	_, dynamic = BuildSystemPromptParts(PromptConfig{Model: "llama-cpp/qwen", ImageSupport: "direct"})
	if !strings.Contains(dynamic, "- Images: you can see attached images") {
		t.Fatalf("Runtime Context must state that the model can see images; got:\n%s", dynamic)
	}
}
