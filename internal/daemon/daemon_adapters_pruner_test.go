// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"fmt"
	"roboticus/internal/agent"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/session"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolPruningQuery_FocusedInspectionPinsFilesystemAlwaysInclude(t *testing.T) {
	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Count markdown files recursively in the target docs dir and return only the number.")
	sess.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	sess.SetTurnEnvelopePolicy("standard", "focused_inspection", "direct filesystem inspection should stay on a focused inspection envelope")

	cfg := resolveToolSearchConfig(core.ToolSearchConfig{})
	if sess.TurnToolProfile() == "focused_inspection" {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, "glob_files", "list_directory", "read_file")
	}
	if !strings.Contains(fmt.Sprint(cfg.AlwaysInclude), "glob_files") {
		t.Fatalf("always_include = %v, want glob_files pinned", cfg.AlwaysInclude)
	}
	if !strings.Contains(fmt.Sprint(cfg.AlwaysInclude), "list_directory") {
		t.Fatalf("always_include = %v, want list_directory pinned", cfg.AlwaysInclude)
	}
}

func TestToolPruningQuery_FocusedAnalysisAuthoringPinsAnalysisAndWriteTools(t *testing.T) {
	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Generate a report on all development projects in my code directory and write it to my Desktop vault.")
	sess.SetTaskVerificationHints("task", "moderate", "execute_directly", nil)
	sess.SetTurnEnvelopePolicy("standard", "focused_analysis_authoring", "inspection-backed report authoring should stay on a focused analysis+authoring envelope")

	cfg := resolveToolSearchConfig(core.ToolSearchConfig{})
	if sess.TurnToolProfile() == "focused_analysis_authoring" {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude,
			"inventory_projects", "search_files", "glob_files", "list_directory", "read_file",
			"bash", "write_file", "edit_file", "get_runtime_context",
		)
	}
	for _, want := range []string{"inventory_projects", "search_files", "bash", "write_file", "get_runtime_context"} {
		if !strings.Contains(fmt.Sprint(cfg.AlwaysInclude), want) {
			t.Fatalf("always_include = %v, want %s pinned", cfg.AlwaysInclude, want)
		}
	}
}

func TestPrunerAdapter_RequiredArtifactWritePinsWriteToolOffProfile(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.WriteFileTool{})
	reg.Register(&tools.EchoTool{})

	pruner := &prunerAdapter{tools: reg}

	// A turn the policy flagged as requiring artifact-write evidence but WITHOUT
	// the focused_analysis_authoring profile — e.g. a plain "write a note to
	// tmp/x.md" turn that reaches the model after the canned direct-write stage
	// was removed (2026-06-10 freeze-break soak: artifact_write_tool_execution_required
	// failed because write_file was pruned off the selected surface and the loop
	// rejected the model's write_file call). The write tool must be pinned by its
	// required operation class, not by the tool profile.
	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Create a short markdown note at tmp/x.md and actually write the file.")
	sess.SetRequiredActionEvidence([]string{string(tools.OperationArtifactWrite)})

	cfg := pruner.resolvedSearchConfig(sess)
	if !strings.Contains(fmt.Sprint(cfg.AlwaysInclude), "write_file") {
		t.Fatalf("required artifact-write turn must pin write_file; always_include = %v", cfg.AlwaysInclude)
	}
}

func TestPrunerAdapter_NoArtifactWriteRequirementDoesNotForcePinWriteTool(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.WriteFileTool{})
	reg.Register(&tools.EchoTool{})

	pruner := &prunerAdapter{tools: reg}

	// A plain conversational turn with no artifact-write requirement must not
	// force the write tool onto the surface — the ranker still decides.
	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("What's the capital of France?")

	cfg := pruner.resolvedSearchConfig(sess)
	if strings.Contains(fmt.Sprint(cfg.AlwaysInclude), "write_file") {
		t.Fatalf("non-write turn must not force-pin write_file; always_include = %v", cfg.AlwaysInclude)
	}
}

func TestPrunerAdapter_ExplicitRegisteredToolMentionPinsTool(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewGholaTool(""))

	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Use the ghola tool to pull the main page of https://www.metacritic.com")

	pruner := &prunerAdapter{
		tools: reg,
		toolSearchCfg: tools.ToolSearchConfig{
			TopK:        1,
			TokenBudget: 10000,
		},
	}
	defs, _, err := pruner.PruneTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("PruneTools returned error: %v", err)
	}
	if len(defs) != 1 {
		t.Fatalf("selected tools = %v, want exactly ghola", defs)
	}
	if got := defs[0].Function.Name; got != "ghola" {
		t.Fatalf("selected tool = %q, want ghola", got)
	}
}

func TestPrunerAdapter_ExplicitToolPinFeedsAlwaysIncluded(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewGholaTool(""))

	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Please reattempt the use of the ghola tool.")

	pruner := &prunerAdapter{
		tools: reg,
		toolSearchCfg: tools.ToolSearchConfig{
			TopK:        1,
			TokenBudget: 10000,
		},
	}
	got := pruner.AlwaysIncluded(sess)
	if !containsString(got, "ghola") {
		t.Fatalf("AlwaysIncluded = %v, want ghola", got)
	}
}

func TestPrunerAdapter_PublicWebReadPinsRegisteredWebTool(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewGholaTool(""))

	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Can you pull the main page of www.metacritic.com?")

	pruner := &prunerAdapter{
		tools: reg,
		toolSearchCfg: tools.ToolSearchConfig{
			TopK:        1,
			TokenBudget: 10000,
		},
	}
	defs, _, err := pruner.PruneTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("PruneTools returned error: %v", err)
	}
	if len(defs) != 1 {
		t.Fatalf("selected tools = %v, want exactly ghola", defs)
	}
	if got := defs[0].Function.Name; got != "ghola" {
		t.Fatalf("selected tool = %q, want ghola", got)
	}
}

func TestPrunerAdapter_LiveWebTurnPinsRegisteredWebTool(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewWebSearchTool("", ""))

	tests := []string{
		"Hello Duncan, what can you tell me about the weather in Mayran, Switzerland?",
		"What's the current stock price for NVIDIA?",
		"Find the latest news about Acme.",
	}
	for _, prompt := range tests {
		t.Run(prompt, func(t *testing.T) {
			sess := session.New("s1", "agent1", "Bot")
			sess.AddUserMessage(prompt)
			// The live-web head decision is recorded by the pipeline at
			// decomposition. The pruner reads it; it does not re-derive it.
			sess.SetTurnLeansLiveWeb(true)

			pruner := &prunerAdapter{
				tools: reg,
				toolSearchCfg: tools.ToolSearchConfig{
					TopK:        1,
					TokenBudget: 10000,
				},
			}
			defs, _, err := pruner.PruneTools(context.Background(), sess)
			if err != nil {
				t.Fatalf("PruneTools returned error: %v", err)
			}
			if len(defs) != 1 {
				t.Fatalf("selected tools = %v, want exactly web_search", defs)
			}
			if got := defs[0].Function.Name; got != "web_search" {
				t.Fatalf("selected tool = %q, want web_search", got)
			}
		})
	}
}

func TestPrunerAdapter_CurrentTurnExecutionContextPinsRegisteredWebTool(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewWebSearchTool("", ""))

	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("give me the whole dataset")
	sess.SetTurnExecutionNote("Current-turn continuation context\nOriginal user task: check Springfield weather and Geneva to Dubai flight disruption data using live web evidence")
	// A continuation never leans live-web on its own text, so the head says no.
	// The obligation comes from the prior turn the pipeline resolved at
	// decomposition, which is what keeps the web tool on the surface here.
	sess.SetPriorLiveWebTurn("check Springfield weather and Geneva to Dubai flight disruptions today")

	pruner := &prunerAdapter{
		tools: reg,
		toolSearchCfg: tools.ToolSearchConfig{
			TopK:        1,
			TokenBudget: 10000,
		},
	}

	if got := pruner.AlwaysIncluded(sess); !containsString(got, "web_search") {
		t.Fatalf("AlwaysIncluded = %v, want web_search from current-turn execution context", got)
	}
	defs, _, err := pruner.PruneTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("PruneTools returned error: %v", err)
	}
	if len(defs) != 1 {
		t.Fatalf("selected tools = %v, want exactly web_search", defs)
	}
	if got := defs[0].Function.Name; got != "web_search" {
		t.Fatalf("selected tool = %q, want web_search", got)
	}
}

func TestPrunerAdapter_PlaywrightMCPWebRequestPinsBrowserTools(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewGholaTool(""))
	reg.Register(stubTool{name: "browser_navigate", description: "Navigate to a URL"})
	reg.Register(stubTool{name: "browser_snapshot", description: "Capture accessibility snapshot"})

	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Can you use the Playwright MCP to surf the page?")
	sess.SetTurnLeansLiveWeb(true)

	pruner := &prunerAdapter{
		tools: reg,
		toolSearchCfg: tools.ToolSearchConfig{
			TopK:        2,
			TokenBudget: 10000,
		},
	}
	defs, _, err := pruner.PruneTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("PruneTools returned error: %v", err)
	}
	names := toolDefNames(defs)
	if !containsString(names, "browser_navigate") {
		t.Fatalf("selected tools = %v, want browser_navigate pinned for Playwright web request", names)
	}
	if containsString(names, "ghola") {
		t.Fatalf("selected tools = %v, want Playwright-specific request to prefer browser tools over ghola", names)
	}
}

func TestPrunerAdapter_WebOrBrowserRequestKeepsHTTPFetchFallback(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewHTTPFetchTool())
	reg.Register(stubTool{name: "browser_navigate", description: "Navigate to a URL"})
	reg.Register(stubTool{name: "browser_snapshot", description: "Capture accessibility snapshot"})

	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("Use a web or browser source-read tool to inspect https://example.com, then write the note.")

	pruner := &prunerAdapter{
		tools: reg,
		toolSearchCfg: tools.ToolSearchConfig{
			TopK:        3,
			TokenBudget: 10000,
		},
	}
	defs, _, err := pruner.PruneTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("PruneTools returned error: %v", err)
	}
	names := toolDefNames(defs)
	if !containsString(names, "http_fetch") {
		t.Fatalf("selected tools = %v, want http_fetch retained as browser-independent source-read fallback", names)
	}
	if !containsString(names, "browser_navigate") {
		t.Fatalf("selected tools = %v, want browser_navigate retained for browser-capable source read", names)
	}
}

func TestPrunerAdapterToolCapabilityLexiconIncludesBrowserAndGhola(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(tools.NewGholaTool(""))
	reg.Register(stubTool{name: "browser_navigate", description: "Navigate to a URL"})
	reg.Register(stubTool{name: "browser_snapshot", description: "Capture accessibility snapshot"})

	pruner := &prunerAdapter{tools: reg}
	lexicon := strings.ToLower(strings.Join(pruner.ToolCapabilityLexicon(), " "))
	for _, want := range []string{"ghola", "browser", "playwright", "mcp", "surf", "page"} {
		if !strings.Contains(lexicon, want) {
			t.Fatalf("ToolCapabilityLexicon missing %q in %q", want, lexicon)
		}
	}
}

func TestExplicitlyRequestedRegisteredTools_DoesNotPinIncidentalMentions(t *testing.T) {
	got := explicitlyRequestedRegisteredTools("Audit bash scripts in this repo.", []string{"bash", "ghola"})
	if len(got) != 0 {
		t.Fatalf("explicitlyRequestedRegisteredTools returned %v, want no pins for incidental mention", got)
	}
}

// Carried tools (hydrated or called in an earlier turn of this session) are
// pinned, so the ranker and MaxTools truncation cannot drop them between turns.
// Unregistered names are not pinned: a tool removed since the earlier turn
// must not reach the surface.
func TestPrunerAdapter_CarriedToolsArePinned(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(tools.NewGholaTool(""))

	sess := session.New("s1", "agent1", "Bot")
	sess.AddUserMessage("approved! go ahead")
	sess.SetCarriedToolNames([]string{"ghola", "removed_tool"})

	pruner := &prunerAdapter{
		tools:         reg,
		toolSearchCfg: tools.ToolSearchConfig{TopK: 1, TokenBudget: 10000},
	}
	got := pruner.AlwaysIncluded(sess)
	if !containsString(got, "ghola") {
		t.Fatalf("AlwaysIncluded = %v, want carried ghola", got)
	}
	if containsString(got, "removed_tool") {
		t.Fatalf("AlwaysIncluded = %v, must not pin an unregistered tool", got)
	}
	defs, _, err := pruner.PruneTools(context.Background(), sess)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range defs {
		found = found || d.Function.Name == "ghola"
	}
	if !found {
		t.Fatalf("PruneTools = %v, want carried ghola on the surface", defs)
	}
}

func TestPrunerAdapter_PinsQueryTableForAgentTableRequests_328(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "tables.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if err := db.SeedBenchmarkAgentTables(ctx, store, "default"); err != nil {
		t.Fatalf("SeedBenchmarkAgentTables: %v", err)
	}

	reg := agent.NewToolRegistry()
	reg.Register(stubTool{name: "query_table", description: "Query an agent-owned database table"})
	reg.Register(stubTool{name: "read_file", description: "Read a file"})
	reg.Register(stubTool{name: "write_file", description: "Write a file"})
	reg.Register(stubTool{name: "list_directory", description: "List directory entries"})

	pruner := &prunerAdapter{
		store:         store,
		tools:         reg,
		toolSearchCfg: tools.ToolSearchConfig{TopK: 2, TokenBudget: 10000},
	}

	t.Run("TOOL_USE:C4 offers query_table in focused_analysis_authoring", func(t *testing.T) {
		sess := session.New("s-c4", "default", "Bot")
		sess.AddUserMessage("Query the agent-owned database tables bench_sessions and bench_tool_costs, analyze the costs, and write a report to the workspace.")
		sess.SetTurnEnvelopePolicy("standard", "focused_analysis_authoring", "report authoring")

		defs, _, err := pruner.PruneTools(ctx, sess)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range defs {
			if d.Function.Name == "query_table" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected query_table on first-call surface, got %v", defs)
		}
	})

	t.Run("unrelated report request does not pin query_table", func(t *testing.T) {
		sess := session.New("s-files", "default", "Bot")
		sess.AddUserMessage("Write a report about the files in this folder")
		sess.SetTurnEnvelopePolicy("standard", "focused_analysis_authoring", "report authoring")

		pinned := pruner.AlwaysIncluded(sess)
		if containsString(pinned, "query_table") {
			t.Fatalf("unrelated file report must not pin query_table, got AlwaysIncluded=%v", pinned)
		}
	})

	t.Run("Query my table bench_sessions pins query_table in every profile", func(t *testing.T) {
		profiles := []string{
			"",
			"focused_inspection",
			"focused_authoring",
			"focused_analysis_authoring",
			"focused_source_code",
			"focused_memory_action",
			"focused_scheduling",
			"focused_web_read",
			"focused_delegation",
		}
		for _, prof := range profiles {
			sess := session.New("s-"+prof, "default", "Bot")
			sess.AddUserMessage("Query my table bench_sessions")
			sess.SetTurnEnvelopePolicy("standard", prof, "test profile")

			pinned := pruner.AlwaysIncluded(sess)
			if !containsString(pinned, "query_table") {
				t.Errorf("profile %q: AlwaysIncluded = %v, want query_table pinned", prof, pinned)
			}
			defs, _, err := pruner.PruneTools(ctx, sess)
			if err != nil {
				t.Fatalf("profile %q: PruneTools: %v", prof, err)
			}
			found := false
			for _, d := range defs {
				if d.Function.Name == "query_table" {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("profile %q: query_table missing from PruneTools defs", prof)
			}
		}
	})
}

func TestPrunerAdapter_ArtifactWriteTurnPinsBothReadAndWriteTools(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&tools.ReadFileTool{})
	reg.Register(&tools.WriteFileTool{})
	reg.Register(&tools.EchoTool{})

	sess := session.New("s-read-write", "default", "Bot")
	sess.AddUserMessage("Can you read ./a.txt and write the summary to ./b.txt?")
	sess.SetRequiredActionEvidence([]string{string(tools.OperationArtifactWrite)})
	sess.SetTurnEnvelopePolicy("standard", "focused_authoring", "test")

	pruner := &prunerAdapter{
		tools: reg,
		toolSearchCfg: tools.ToolSearchConfig{
			TopK:        1,
			TokenBudget: 10000,
		},
	}
	defs, _, err := pruner.PruneTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("PruneTools: %v", err)
	}
	names := toolDefNames(defs)
	if !containsString(names, "read_file") {
		t.Fatalf("selected tools = %v, want read_file alongside write_file", names)
	}
	if !containsString(names, "write_file") {
		t.Fatalf("selected tools = %v, want write_file", names)
	}
}
