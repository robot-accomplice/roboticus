package agentstate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

func agentTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "agents.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// primaryCfg builds a config whose primary agent is named "duncan".
func primaryCfg(t *testing.T) (*core.Config, string) {
	t.Helper()
	cfg := core.DefaultConfig()
	cfg.Agent.Name = "duncan"
	cfg.Agent.ID = "agent-duncan-id"
	cfg.Models.Primary = "qwen2.5-14b"

	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("agent.name = \"duncan\"\nagent.id = \"agent-duncan-id\"\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return &cfg, path
}

// TestNormalizeFallbacks_NeverListsThePrimaryAsItsOwnFallback pins the invariant that gives
// failover meaning.
//
// WHY: a fallback identical to the primary is not a fallback -- when the primary fails, routing
// would retry the SAME model and fail identically, turning a recoverable outage into a loop
// while looking configured for resilience.
func TestNormalizeFallbacks_NeverListsThePrimaryAsItsOwnFallback(t *testing.T) {
	got := normalizeFallbacks([]string{"qwen2.5-14b", "claude-sonnet-5", "qwen2.5-14b"}, "qwen2.5-14b")
	for _, f := range got {
		if f == "qwen2.5-14b" {
			t.Fatalf("the primary must never appear in its own fallback chain: %v", got)
		}
	}
	if len(got) != 1 || got[0] != "claude-sonnet-5" {
		t.Errorf("expected the primary filtered out and duplicates collapsed, got %v", got)
	}
}

// TestNormalizeFallbacks_DedupesAndDropsBlanks: a duplicated fallback wastes a whole retry on a
// model that just failed, and a blank entry would route to a nameless model.
func TestNormalizeFallbacks_DedupesAndDropsBlanks(t *testing.T) {
	got := normalizeFallbacks([]string{"a", "  ", "b", "a", ""}, "primary")
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("expected [a b] with blanks dropped and dupes collapsed, got %v", got)
	}
}

// TestMatchesPrimaryAgent_ByNameOrIDCaseInsensitively: this predicate CHOOSES THE BRANCH -- config
// versus the subagent table. If an operator typing "Duncan" missed the match, their orchestrator
// model change would be silently written to a subagent row instead, and the orchestrator would
// keep running the old model.
func TestMatchesPrimaryAgent_ByNameOrIDCaseInsensitively(t *testing.T) {
	cfg, _ := primaryCfg(t)

	for _, name := range []string{"duncan", "Duncan", "  DUNCAN  ", "agent-duncan-id", "AGENT-DUNCAN-ID"} {
		if !matchesPrimaryAgent(name, cfg) {
			t.Errorf("%q must resolve to the primary agent (name or id, case-insensitive)", name)
		}
	}
	for _, name := range []string{"", "researcher", "duncan-2"} {
		if matchesPrimaryAgent(name, cfg) {
			t.Errorf("%q must NOT be treated as the primary agent", name)
		}
	}
}

// TestPatchRosterModel_RoutesPrimaryToConfig pins the branch the doc comment says connectors must
// not own: a primary-agent change is a CONFIG patch (models.primary + fallbacks), reported as the
// orchestrator role with the model order routing will actually use.
func TestPatchRosterModel_RoutesPrimaryToConfig(t *testing.T) {
	store := agentTestStore(t)
	cfg, cfgPath := primaryCfg(t)

	res, err := PatchRosterModel(context.Background(), store, cfg, ModelPatchRequest{
		Agent:      "duncan",
		Model:      "qwen2.5-7b",
		Fallbacks:  []string{"claude-sonnet-5", "qwen2.5-7b"}, // includes the new primary: must be dropped
		ConfigPath: cfgPath,
	})
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if res.Role != "orchestrator" {
		t.Errorf("a primary-agent change must be routed to config as the orchestrator, got role %q", res.Role)
	}
	if res.OldModel != "qwen2.5-14b" || res.NewModel != "qwen2.5-7b" {
		t.Errorf("patch must report the real transition, got %s -> %s", res.OldModel, res.NewModel)
	}
	// The live config must reflect the change: a result that claims "patched" while the running
	// config still holds the old model is the false-success class.
	if cfg.Models.Primary != "qwen2.5-7b" {
		t.Errorf("the in-memory config must be updated, got %q", cfg.Models.Primary)
	}
	if len(res.ModelOrder) == 0 || res.ModelOrder[0] != "qwen2.5-7b" {
		t.Errorf("model order must lead with the new primary, got %v", res.ModelOrder)
	}
	for _, m := range res.ModelOrder[1:] {
		if m == "qwen2.5-7b" {
			t.Errorf("the new primary must not also appear as its own fallback: %v", res.ModelOrder)
		}
	}
}

// TestPatchRosterModel_RoutesSubagentToStore: anything that is not the primary is persisted
// subagent state, NOT a config edit. Writing a subagent's model into models.primary would
// repoint the orchestrator -- the whole roster -- at a model meant for one worker.
func TestPatchRosterModel_RoutesSubagentToStore(t *testing.T) {
	store := agentTestStore(t)
	cfg, _ := primaryCfg(t)
	before := cfg.Models.Primary
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model) VALUES (?,?,?)`, "sa-1", "researcher", "old-model"); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}

	res, err := PatchRosterModel(context.Background(), store, cfg, ModelPatchRequest{
		Agent: "researcher",
		Model: "claude-haiku-4-5",
	})
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if res.Role != "subagent" {
		t.Errorf("a non-primary agent must be routed to the subagent store, got role %q", res.Role)
	}
	if cfg.Models.Primary != before {
		t.Errorf("a subagent patch must NOT repoint the orchestrator's model: %q -> %q", before, cfg.Models.Primary)
	}
}

// TestPatchRosterModel_RejectsIncompleteInput: agent and model are what identify WHO moves to
// WHAT. Defaulting either would silently route some agent to some model nobody asked for.
func TestPatchRosterModel_RejectsIncompleteInput(t *testing.T) {
	store := agentTestStore(t)
	cfg, _ := primaryCfg(t)
	ctx := context.Background()

	if _, err := PatchRosterModel(ctx, store, cfg, ModelPatchRequest{Model: "m"}); !errors.Is(err, ErrInvalidModelPatch) {
		t.Errorf("missing agent must be rejected with ErrInvalidModelPatch, got %v", err)
	}
	if _, err := PatchRosterModel(ctx, store, cfg, ModelPatchRequest{Agent: "duncan"}); !errors.Is(err, ErrInvalidModelPatch) {
		t.Errorf("missing model must be rejected with ErrInvalidModelPatch, got %v", err)
	}
	// Subagent path with no store: report it rather than panicking on the routing surface.
	if _, err := PatchRosterModel(ctx, nil, cfg, ModelPatchRequest{Agent: "researcher", Model: "m"}); !errors.Is(err, ErrInvalidModelPatch) {
		t.Errorf("a subagent patch with no store must be reported, got %v", err)
	}
}

// TestPatchRosterModel_UnknownSubagentFailsLoud: patching an agent that does not exist must
// ERROR rather than report "patched". A silent success here would tell an operator their
// subagent was repointed while it kept running the old model.
func TestPatchRosterModel_UnknownSubagentFailsLoud(t *testing.T) {
	store := agentTestStore(t)
	cfg, _ := primaryCfg(t)

	if _, err := PatchRosterModel(context.Background(), store, cfg, ModelPatchRequest{
		Agent: "does-not-exist",
		Model: "claude-haiku-4-5",
	}); err == nil {
		t.Fatal("patching an unknown subagent must fail loudly, not report success")
	}
}
