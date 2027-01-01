package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestConfigValidateTool_ReportsCleanAndUnknownKeys(t *testing.T) {
	cfg := core.DefaultConfig()
	holder := core.NewConfigHolder(&cfg)

	cleanPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(cleanPath, []byte("[agent]\nname = \"Roboticus\"\n"), 0o600); err != nil {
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
	if err := os.WriteFile(dirtyPath, []byte("[agent]\nname = \"Roboticus\"\n[security]\nnonexistent_knob = true\n"), 0o600); err != nil {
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

func TestListRecentTurnsTool_EmptyAndRecordedTurns(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	tool := NewListRecentTurnsTool(store)
	emptyRes, err := tool.Execute(ctx, `{}`, &Context{})
	if err != nil {
		t.Fatalf("list_recent_turns empty: %v", err)
	}
	if !strings.Contains(emptyRes.Output, "No recorded turns found") {
		t.Fatalf("unexpected empty output: %s", emptyRes.Output)
	}

	_, err = store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (id, turn_id, session_id, channel, status, final_model, total_ms, tool_call_count, primary_diagnosis, created_at)
		 VALUES ('id-1', 'turn-abc', 'sess-1', 'api', 'ok', 'bundled-local', 1200, 2, '', '2026-12-25T04:00:00Z'),
		        ('id-2', 'turn-xyz', 'sess-2', 'cli', 'error', 'bundled-local', 5400, 0, 'timeout', '2026-12-25T04:05:00Z')`)
	if err != nil {
		t.Fatalf("seed turn_diagnostics: %v", err)
	}

	allRes, err := tool.Execute(ctx, `{"limit":5}`, &Context{})
	if err != nil {
		t.Fatalf("list_recent_turns all: %v", err)
	}
	if !strings.Contains(allRes.Output, "turn-xyz") || !strings.Contains(allRes.Output, "turn-abc") {
		t.Fatalf("expected both turns in output, got:\n%s", allRes.Output)
	}

	sessRes, err := tool.Execute(ctx, `{"session_id":"sess-2"}`, &Context{})
	if err != nil {
		t.Fatalf("list_recent_turns filtered: %v", err)
	}
	if !strings.Contains(sessRes.Output, "turn-xyz") || strings.Contains(sessRes.Output, "turn-abc") {
		t.Fatalf("expected only sess-2 turn, got:\n%s", sessRes.Output)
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

func TestGetDaemonStatusTool_ReportsRuntimeAndLiveConfig(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Server.Bind = "127.0.0.1"
	cfg.Server.Port = 18830
	cfg.Database.Path = filepath.Join(t.TempDir(), "roboticus.db")
	holder := core.NewConfigHolder(&cfg)

	tool := NewGetDaemonStatusTool("1.7.0-test", &cfg, holder)
	tool.configPath = filepath.Join(t.TempDir(), "roboticus.toml")
	tool.SetChatHostBackendGetter(func() string { return "cuda" })

	res, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("get_daemon_status: %v", err)
	}
	for _, want := range []string{
		"Status: running",
		"Version: 1.7.0-test",
		"Listen address: 127.0.0.1:18830",
		"Database path: " + cfg.Database.Path,
		"Local chat host backend: cuda",
	} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("expected %q in output, got:\n%s", want, res.Output)
		}
	}
}

func TestGCModelsTool_DryRunAndApplyPreservesReferencedWeights(t *testing.T) {
	instanceDir := t.TempDir()
	embedderDir := filepath.Join(instanceDir, "embedder")
	if err := os.MkdirAll(embedderDir, 0o755); err != nil {
		t.Fatalf("mkdir embedder: %v", err)
	}

	activeFile := filepath.Join(embedderDir, "active.gguf")
	orphanFile := filepath.Join(embedderDir, "orphan.gguf")
	if err := os.WriteFile(activeFile, []byte("active-weights"), 0o600); err != nil {
		t.Fatalf("write active: %v", err)
	}
	if err := os.WriteFile(orphanFile, []byte("orphan-weights-bytes"), 0o600); err != nil {
		t.Fatalf("write orphan: %v", err)
	}

	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(instanceDir, "roboticus.db")
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = "active.gguf"
	holder := core.NewConfigHolder(&cfg)

	tool := NewGCModelsTool(&cfg, holder)
	if tool.Risk() != RiskDangerous {
		t.Fatalf("expected gc_models RiskDangerous, got %v", tool.Risk())
	}

	// Default dry-run must list the orphan without deleting either file.
	dryRes, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("gc_models dry-run: %v", err)
	}
	if !strings.Contains(dryRes.Output, "orphan.gguf") || !strings.Contains(dryRes.Output, "Dry run:") {
		t.Fatalf("unexpected dry-run output: %s", dryRes.Output)
	}
	if strings.Contains(dryRes.Output, "active.gguf") {
		t.Fatalf("active weight must never be listed as orphan: %s", dryRes.Output)
	}
	if _, err := os.Stat(orphanFile); err != nil {
		t.Fatalf("dry-run must not delete orphan file: %v", err)
	}

	// apply=true must delete only orphan.gguf and preserve active.gguf.
	applyRes, err := tool.Execute(context.Background(), `{"apply":true}`, &Context{})
	if err != nil {
		t.Fatalf("gc_models apply: %v", err)
	}
	if !strings.Contains(applyRes.Output, "Reclaimed") || !strings.Contains(applyRes.Output, "1 weight file(s)") {
		t.Fatalf("unexpected apply output: %s", applyRes.Output)
	}
	if _, err := os.Stat(orphanFile); !os.IsNotExist(err) {
		t.Fatalf("expected orphan.gguf deleted, stat err=%v", err)
	}
	if _, err := os.Stat(activeFile); err != nil {
		t.Fatalf("active.gguf must be preserved: %v", err)
	}

	// Subsequent call reports nothing to reclaim.
	cleanRes, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil {
		t.Fatalf("gc_models clean: %v", err)
	}
	if !strings.Contains(cleanRes.Output, "No orphaned model weights") {
		t.Fatalf("expected clean output, got: %s", cleanRes.Output)
	}
}

func TestListMechanicAuditTool_ListsRecordedEntries(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	tool := NewListMechanicAuditTool(store)
	emptyRes, err := tool.Execute(ctx, `{}`, &Context{})
	if err != nil || !strings.Contains(emptyRes.Output, "No mechanic audit records found") {
		t.Fatalf("unexpected empty result: res=%+v err=%v", emptyRes, err)
	}

	if err := store.RecordMechanicAudit(ctx, db.MechanicAuditEntry{
		Domain:   "autonomic",
		Tier:     "propose-only",
		Outcome:  "applied",
		Summary:  "reduce ctx_size 16384 -> 12288",
		Reversal: "restore backup",
	}); err != nil {
		t.Fatalf("seed mechanic_audit: %v", err)
	}

	res, err := tool.Execute(ctx, `{"domain":"autonomic","limit":5}`, &Context{})
	if err != nil {
		t.Fatalf("list_mechanic_audit: %v", err)
	}
	if !strings.Contains(res.Output, "autonomic (propose-only) applied: reduce ctx_size") || !strings.Contains(res.Output, "[reversal: restore backup]") {
		t.Fatalf("unexpected audit output:\n%s", res.Output)
	}
}

func TestGetTurnTraceTool_ReadsRecordedStages(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	tool := NewGetTurnTraceTool(store)
	if TaintsTurn(tool.Name()) {
		t.Fatal("get_turn_trace must be in ownTextTools (must not taint the turn)")
	}
	missing, err := tool.Execute(ctx, `{"turn_id":"missing-turn"}`, &Context{})
	if err != nil || !strings.Contains(missing.Output, "No pipeline trace recorded") {
		t.Fatalf("unexpected missing trace result: res=%+v err=%v", missing, err)
	}

	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json) VALUES (?, ?, ?, ?, ?, ?)`,
		"trace-1", "turn-42", "sess-1", "api", 1250,
		`[{"name":"validation","duration_ms":5,"status":"ok"},{"name":"inference","duration_ms":1200,"status":"ok"}]`,
	); err != nil {
		t.Fatalf("seed pipeline_traces: %v", err)
	}

	res, err := tool.Execute(ctx, `{"turn_id":"turn-42"}`, &Context{})
	if err != nil {
		t.Fatalf("get_turn_trace: %v", err)
	}
	if !strings.Contains(res.Output, "trace-1") || !strings.Contains(res.Output, "inference: 1200ms [ok]") {
		t.Fatalf("unexpected trace output:\n%s", res.Output)
	}
}
