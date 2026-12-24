package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/internal/llm"
	"kopos/internal/testutil"
)

func TestConfigValidateTool_ReportsCleanAndUnknownKeys(t *testing.T) {
	cfg := core.DefaultConfig()
	holder := core.NewConfigHolder(&cfg)

	cleanPath := filepath.Join(t.TempDir(), "kopos.toml")
	if err := os.WriteFile(cleanPath, []byte("[agent]\nname = \"Kopos\"\n"), 0o600); err != nil {
		t.Fatalf("write clean config: %v", err)
	}
	tool := NewConfigValidateTool(&cfg, holder)
	tool.configPath = cleanPath

	res, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("validate_config clean: %v", err)
	}
	if !strings.Contains(res.Output, "Schema validation: OK") || !strings.Contains(res.Output, "Unsupported keys: none") {
		t.Fatalf("unexpected clean output: %s", res.Output)
	}

	dirtyPath := filepath.Join(t.TempDir(), "dirty.toml")
	if err := os.WriteFile(dirtyPath, []byte("[agent]\nname = \"Kopos\"\n[security]\nnonexistent_knob = true\n"), 0o600); err != nil {
		t.Fatalf("write dirty config: %v", err)
	}
	tool.configPath = dirtyPath
	resDirty, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("validate_config dirty: %v", err)
	}
	if !strings.Contains(resDirty.Output, "security.nonexistent_knob") {
		t.Fatalf("expected unknown key reported, got: %s", resDirty.Output)
	}
}

func TestListSessionsTool_ListsRecentSessions(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	sess, err := store.FindOrCreateSession(ctx, "agent-1", "api:standup")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	tool := NewListSessionsTool(store)
	res, err := tool.Execute(ctx, `{"limit":5}`, &Context{AgentID: "agent-1"})
	if err != nil {
		t.Fatalf("list_sessions: %v", err)
	}
	if !strings.Contains(res.Output, sess.ID) {
		t.Fatalf("expected session %q in output, got: %s", sess.ID, res.Output)
	}
}

func TestGetTurnDiagnosticsTool_MissingAndRecordedTurn(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	tool := NewGetTurnDiagnosticsTool(store)
	resMissing, err := tool.Execute(ctx, `{"turn_id":"turn-none"}`, &Context{})
	if err != nil {
		t.Fatalf("missing turn: %v", err)
	}
	if !strings.Contains(resMissing.Output, "No diagnostics recorded") {
		t.Fatalf("unexpected missing output: %s", resMissing.Output)
	}

	if _, err := tool.Execute(ctx, `{}`, &Context{}); err == nil {
		t.Fatal("expected error when turn_id is empty")
	}
}

type stubRoutingStatusProvider struct {
	primary   string
	fallbacks []string
	backend   string
	statuses  []llm.ProviderStatus
}

func (s stubRoutingStatusProvider) Primary() string            { return s.primary }
func (s stubRoutingStatusProvider) Fallbacks() []string        { return s.fallbacks }
func (s stubRoutingStatusProvider) ChatHostBackend() string    { return s.backend }
func (s stubRoutingStatusProvider) Status() []llm.ProviderStatus { return s.statuses }

func TestGetRoutingStatusTool_ReportsPrimaryFallbacksAndBreakers(t *testing.T) {
	tool := NewGetRoutingStatusTool(stubRoutingStatusProvider{
		primary:   "bundled-llama.cpp/bundled-local",
		fallbacks: []string{"anthropic/claude-sonnet"},
		backend:   "cuda",
		statuses: []llm.ProviderStatus{
			{Name: "bundled-llama.cpp", Format: llm.FormatOpenAI, IsLocal: true, State: llm.CircuitClosed, HealthState: "healthy"},
			{Name: "anthropic", Format: llm.FormatAnthropic, IsLocal: false, State: llm.CircuitOpen, HealthState: "unavailable", CreditTripped: true},
		},
	})
	res, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("get_routing_status: %v", err)
	}
	for _, want := range []string{
		"Primary model: bundled-llama.cpp/bundled-local",
		"Fallbacks (1): anthropic/claude-sonnet",
		"Local chat host backend: cuda",
		"bundled-llama.cpp (local, openai)",
		"anthropic (cloud, anthropic)",
		"[credit_tripped]",
	} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("expected %q in output, got:\n%s", want, res.Output)
		}
	}
}
