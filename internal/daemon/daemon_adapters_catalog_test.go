// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"fmt"
	"roboticus/internal/agent"
	"roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBuildAgentContext_UsesMinimalPromptProfileForSubagent(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model, role, enabled) VALUES ('sa-1', 'automation_scripting', 'auto', 'subagent', 1)`); err != nil {
		t.Fatalf("seed sub_agents: %v", err)
	}

	sess := session.New("s1", "automation_scripting", "automation_scripting")
	sess.AddUserMessage("do the task")

	ctx := buildAgentContext(context.Background(), sess, store, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName:   "Duncan",
		Personality: "Friendly and helpful.",
		Operator:    "Operator prefers dry humor.",
		Directives:  "Optimize for operator rapport.",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatal("expected system prompt message")
	}
	if req.AgentRole != "subagent" {
		t.Fatalf("request agent role = %q, want subagent", req.AgentRole)
	}
	prompt := req.Messages[0].Content
	if strings.Contains(prompt, "## Identity") {
		t.Fatal("subagent context should not include identity block")
	}
	if strings.Contains(prompt, "## Operator Context") {
		t.Fatal("subagent context should not include operator context block")
	}
	if strings.Contains(prompt, "## Active Directives") {
		t.Fatal("subagent context should not include active directives block")
	}
	if !strings.Contains(prompt, "specialist subagent") {
		t.Fatal("subagent context should include orchestration block")
	}
}

// TestBuildAgentContext_CatalogAndRequestToolsResident asserts two invariants
// introduced in v1.1.0:
//
//	(a) request_tools is resident-native (always in req.Tools) — so the model
//	    can call it without first hydrating it from the catalog.
//	(b) when the registry contains more tools than the native head allows, a
//	    "Tool catalog" system message is injected so the model knows what else
//	    is reachable.
//
// Both paths are exercised here via the FALLBACK selection path (sess has no
// pre-selected defs), which is the one where buildAgentContext calls
// SelectToolDefsWithCatalog directly.
func TestBuildAgentContext_CatalogAndRequestToolsResident(t *testing.T) {
	// Build a registry with request_tools + many stub tools that push the
	// total count above the native head so a catalog is produced.
	reg := agent.NewToolRegistry()
	reg.Register(&tools.RequestToolsTool{})

	// Register enough stub tools that at least some fall into the catalog band.
	// DefaultToolSearchConfig has TopK=15; adding 20 extras ensures the catalog
	// band is non-empty when embeddings are absent (all score equally, so AlwaysInclude
	// wins the head, extras overflow into catalog).
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("stub_tool_%02d", i)
		reg.Register(stubTool{
			name:        name,
			description: fmt.Sprintf("stub tool %d for catalog test", i),
		})
	}

	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("do something")

	cfg := tools.DefaultToolSearchConfig()
	ctx := buildAgentContext(context.Background(), sess, nil, reg, nil, cfg, agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)

	// (a) request_tools must be resident-native in req.Tools.
	var requestToolsFound bool
	for _, td := range req.Tools {
		if td.Function.Name == "request_tools" {
			requestToolsFound = true
			break
		}
	}
	if !requestToolsFound {
		names := make([]string, 0, len(req.Tools))
		for _, td := range req.Tools {
			names = append(names, td.Function.Name)
		}
		t.Fatalf("request_tools not found in req.Tools; got %v", names)
	}

	// (b) A "Tool catalog" system message must be present (we have more tools
	// than the native head).
	var catalogFound bool
	for _, msg := range req.Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "Tool catalog") {
			catalogFound = true
			break
		}
	}
	if !catalogFound {
		t.Fatal("expected Tool catalog system message; none found in req.Messages")
	}
}

// TestRenderToolCatalog_EmptyReturnsEmpty and TestRenderToolCatalog_FormatsProperly
// verify the renderToolCatalog helper in isolation.
func TestRenderToolCatalog_EmptyReturnsEmpty(t *testing.T) {
	if got := renderToolCatalog(nil); got != "" {
		t.Fatalf("renderToolCatalog(nil) = %q, want empty string", got)
	}
}

func TestRenderToolCatalog_FormatsProperly(t *testing.T) {
	entries := []tools.ToolCatalogEntry{
		{Name: "calendar_read", Description: "Read calendar events"},
		{Name: "crm_query", Description: "Query the CRM"},
	}
	got := renderToolCatalog(entries)
	if !strings.Contains(got, "Tool catalog") {
		t.Fatalf("renderToolCatalog output missing header: %q", got)
	}
	if !strings.Contains(got, "- calendar_read: Read calendar events") {
		t.Fatalf("renderToolCatalog output missing first entry: %q", got)
	}
	if !strings.Contains(got, "- crm_query: Query the CRM") {
		t.Fatalf("renderToolCatalog output missing second entry: %q", got)
	}
}

// ---------------------------------------------------------------------------
// streamAdapter.PrepareStream
// ---------------------------------------------------------------------------

func TestStreamAdapter_PrepareStream(t *testing.T) {
	store := testutil.TempStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"choices":[{"message":{"content":"hi"}}]}`)
	}))
	defer srv.Close()

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "test", URL: srv.URL, Format: llm.FormatOpenAI}},
		Primary:   "test/gpt-test",
	}, store)
	if err != nil {
		t.Fatalf("llm: %v", err)
	}
	defer llmSvc.Drain(5 * time.Second)

	a := &streamAdapter{
		llmSvc:       llmSvc,
		tools:        nil,
		promptConfig: agent.PromptConfig{AgentName: "Bot"},
	}

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Hello")

	req, err := a.PrepareStream(context.Background(), sess)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if req == nil {
		t.Fatal("request should not be nil")
	}
	if !req.Stream {
		t.Error("stream flag should be set")
	}
	if len(req.Messages) == 0 {
		t.Error("should have messages")
	}
}

func TestCompactCatalogDescription_TruncatesToOneLine(t *testing.T) {
	long := "Search the mailbox using structured IMAP filters.\nSecond paragraph with parameter guidance and examples."
	got := compactCatalogDescription(long, 80)
	if strings.Contains(got, "\n") {
		t.Fatalf("expected single line, got %q", got)
	}
	if len([]rune(got)) > 80 {
		t.Fatalf("expected <= 80 runes, got %d (%q)", len([]rune(got)), got)
	}
	if !strings.HasPrefix(got, "Search the mailbox using structured IMAP filters.") {
		t.Fatalf("expected first sentence preserved, got %q", got)
	}

	// Negative maxRunes disables truncation (while still collapsing whitespace to one line).
	full := compactCatalogDescription(long, -1)
	wantFull := "Search the mailbox using structured IMAP filters. Second paragraph with parameter guidance and examples."
	if full != wantFull {
		t.Fatalf("negative maxRunes must preserve full description, got %q", full)
	}

	// Zero falls back to DefaultToolCatalogDescMaxRunes (80).
	veryLong := strings.Repeat("word ", 40)
	def := compactCatalogDescription(veryLong, 0)
	if len([]rune(def)) > 80 {
		t.Fatalf("zero maxRunes must cap at 80 runes, got %d", len([]rune(def)))
	}
}

func TestRenderToolCatalogWithMaxRunes(t *testing.T) {
	entries := []tools.ToolCatalogEntry{
		{
			Name:        "search_mail",
			Description: "Search mailbox messages by sender, subject, date, or full text. Use list_mail_folders first when the folder name is unknown. Supports pagination.",
		},
	}
	compact := renderToolCatalogWithMaxRunes(entries, 60)
	full := renderToolCatalogWithMaxRunes(entries, -1)
	if len(compact) >= len(full) {
		t.Fatalf("compact catalog (%d bytes) should be smaller than full catalog (%d bytes)", len(compact), len(full))
	}
	if !strings.Contains(compact, "- search_mail:") {
		t.Fatalf("expected tool name in compact catalog, got %q", compact)
	}
}
