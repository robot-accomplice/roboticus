package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"roboticus/internal/agencystate"
	"roboticus/internal/core"
	"roboticus/internal/plugin"
	"roboticus/internal/skillstate"
	"roboticus/internal/testutil"
)

type topicStubPlugin struct{}

func (topicStubPlugin) Name() string    { return "web-research" }
func (topicStubPlugin) Version() string { return "1.0.0" }
func (topicStubPlugin) Tools() []plugin.ToolDef {
	return []plugin.ToolDef{{Name: "search_web", Description: "Search the web"}}
}
func (topicStubPlugin) Init() error { return nil }
func (topicStubPlugin) ExecuteTool(context.Context, string, json.RawMessage) (*plugin.ToolResult, error) {
	return &plugin.ToolResult{Success: true}, nil
}
func (topicStubPlugin) Shutdown() error { return nil }

func TestBuildTopicSnapshots_SkillsUsesSharedProducer(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, version, risk_level)
		 VALUES ('sk1', 'web-research', 'structured', '/tmp/web-research.md', 'abc', 1, '1.0.0', 'Safe')`); err != nil {
		t.Fatalf("seed skill: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	snapshot, ok := snapshots[TopicSkills]
	if !ok {
		t.Fatal("skills topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("skills snapshot type = %T", snapshot())
	}
	skills, ok := payload["skills"].([]skillstate.Skill)
	if !ok {
		t.Fatalf("skills type = %T", payload["skills"])
	}
	if len(skills) != 1 || skills[0].Name != "web-research" {
		t.Fatalf("skills = %#v, want web-research", skills)
	}
	catalog, ok := payload["catalog"].(map[string]any)
	if !ok {
		t.Fatalf("catalog type = %T", payload["catalog"])
	}
	if catalog["skills"] == nil || catalog["plugins"] == nil || catalog["apps"] == nil || catalog["themes"] == nil {
		t.Fatalf("catalog missing expected sections: %#v", catalog)
	}
}

func TestBuildTopicSnapshots_SkillsDoesNotReplayCatalogHandler(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	if strings.Contains(string(raw), "invokeHandler(routes.GetSkillsCatalog") {
		t.Fatal("skills topic retained catalog handler replay")
	}
}

func TestBuildTopicSnapshots_DoesNotReplayHTTPHandlers(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	source := string(raw)
	for _, forbidden := range []string{
		"invokeHandler",
		"httptest",
		"map[string]http.HandlerFunc",
		"routes.AgentStatus(",
		"routes.GetAvailableModels(",
		"routes.GetRoster(",
		"routes.ListSubagents(",
		"routes.ListApprovals(",
		"routes.ListMCPServers(",
	} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("topic snapshot retained HTTP handler replay marker %q", forbidden)
		}
	}
}

func TestBuildTopicSnapshots_CoreOperatorTopicsUseSharedProducers(t *testing.T) {
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Agent.ID = "duncan"
	cfg.Agent.Name = "Duncan"
	cfg.Models.Primary = "deepseek/deepseek-v4-flash"
	cfg.MCP.Servers = []core.MCPServerEntry{{
		Name:      "local-tools",
		Transport: "stdio",
		Command:   "roboticus-tools",
		Enabled:   true,
	}}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, enabled, created_at)
		 VALUES ('sa1', 'researcher', 'Researcher', 'gpt-4', 'specialist', 'does research', 1, datetime('now'))`); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Store: store, Config: &cfg})
	for _, topic := range []string{
		TopicAgentStatus,
		TopicModels,
		TopicRoster,
		TopicSubagents,
		TopicApprovals,
		TopicAgency,
		TopicMCP,
	} {
		if snapshots[topic] == nil {
			t.Fatalf("topic %q snapshot missing", topic)
		}
	}
	status, ok := snapshots[TopicAgentStatus]().(map[string]any)
	if !ok || status["agent_name"] != "Duncan" {
		t.Fatalf("agent status = %#v, want Duncan", status)
	}
	models, ok := snapshots[TopicModels]().(map[string]any)
	if !ok || models["models"] == nil {
		t.Fatalf("models = %#v, want models key", models)
	}
	roster, ok := snapshots[TopicRoster]().(map[string]any)
	if !ok || roster["count"] != 2 {
		t.Fatalf("roster = %#v, want orchestrator + subagent", roster)
	}
	subagents, ok := snapshots[TopicSubagents]().(map[string]any)
	if !ok {
		t.Fatalf("subagents type = %T", snapshots[TopicSubagents]())
	}
	agents, ok := subagents["agents"].([]map[string]any)
	if !ok || len(agents) != 1 || agents[0]["name"] != "researcher" {
		t.Fatalf("subagents = %#v, want researcher row", subagents)
	}
	approvals, ok := snapshots[TopicApprovals]().(map[string]any)
	if !ok || approvals["approvals"] == nil {
		t.Fatalf("approvals = %#v, want approvals key", approvals)
	}
	agencySnapshot, ok := snapshots[TopicAgency]().(agencystate.Snapshot)
	if !ok || agencySnapshot.NotificationPolicy == "" {
		t.Fatalf("agency = %#v, want agency snapshot", snapshots[TopicAgency]())
	}
	mcp, ok := snapshots[TopicMCP]().(map[string]any)
	if !ok {
		t.Fatalf("mcp type = %T", snapshots[TopicMCP]())
	}
	servers, ok := mcp["servers"].([]map[string]any)
	if !ok || len(servers) != 1 || servers[0]["name"] != "local-tools" {
		t.Fatalf("mcp servers = %#v, want local-tools", mcp)
	}
}

func TestBuildTopicSnapshots_PluginsUsesSharedProducer(t *testing.T) {
	reg := plugin.NewRegistry(nil, nil, plugin.PermissionPolicy{})
	if err := reg.Register(topicStubPlugin{}); err != nil {
		t.Fatalf("register plugin: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Plugins: reg})
	snapshot, ok := snapshots[TopicPlugins]
	if !ok {
		t.Fatal("plugins topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("plugins snapshot type = %T", snapshot())
	}
	plugins, ok := payload["plugins"].([]plugin.PluginInfo)
	if !ok {
		t.Fatalf("plugins type = %T", payload["plugins"])
	}
	if len(plugins) != 1 || plugins[0].Name != "web-research" {
		t.Fatalf("plugins = %#v, want web-research", plugins)
	}
}

func TestBuildTopicSnapshots_WalletUsesSharedProducer(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO identity (key, value) VALUES ('wallet_address', '0xabc')`); err != nil {
		t.Fatalf("seed wallet address: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	snapshot, ok := snapshots[TopicWallet]
	if !ok {
		t.Fatal("wallet topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("wallet snapshot type = %T", snapshot())
	}
	if payload["balance"] == nil || payload["address"] == nil {
		t.Fatalf("wallet payload missing balance/address: %#v", payload)
	}
}

func TestBuildTopicSnapshots_BreakersUsesSharedProducer(t *testing.T) {
	cfg := core.DefaultConfig()
	snapshots := BuildTopicSnapshots(&AppState{Config: &cfg})
	snapshot, ok := snapshots[TopicBreakers]
	if !ok {
		t.Fatal("breakers topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("breakers snapshot type = %T", snapshot())
	}
	if payload["note"] != "closed" {
		t.Fatalf("breaker note = %v, want closed", payload["note"])
	}
}

func TestBuildTopicSnapshots_RoutingBreakersDoesNotReplayHandler(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	source := string(raw)
	for _, forbidden := range []string{
		"invokeHandler(routes.GetBreakers",
		"invokeHandler(routes.GetRoutingDiagnostics",
	} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("routing topic retained handler replay %q", forbidden)
		}
	}
}

func TestBuildTopicSnapshots_RoutingDiagnosticsUsesSharedProducer(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = "deepseek/deepseek-v4-flash"

	snapshots := BuildTopicSnapshots(&AppState{Config: &cfg})
	snapshot, ok := snapshots[TopicRouting]
	if !ok {
		t.Fatal("routing topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("routing snapshot type = %T", snapshot())
	}
	diagnostics, ok := payload["diagnostics"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostics type = %T", payload["diagnostics"])
	}
	config, ok := diagnostics["config"].(map[string]any)
	if !ok {
		t.Fatalf("routing diagnostics config type = %T", diagnostics["config"])
	}
	if config["primary"] != "deepseek/deepseek-v4-flash" {
		t.Fatalf("routing diagnostics primary = %v", config["primary"])
	}
}
