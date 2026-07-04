package db

import (
	"context"
	"testing"
)

// TestSkillsRepository_CLIAllowlistRoundTrip proves the per-skill cli_allowlist
// (F19) persists through Upsert and reads back on GetByName/List, so the
// scoped_cli runner can query it at runtime.
func TestSkillsRepository_CLIAllowlistRoundTrip(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	ctx := context.Background()

	row := makeTestSkill("sk-rust", "rust-cli", "structured")
	row.CLIAllowlistJSON = `["cargo","rustc"]`
	if err := repo.Upsert(ctx, row); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	got, err := repo.GetByName(ctx, "rust-cli")
	if err != nil || got == nil {
		t.Fatalf("GetByName: %v (got=%v)", err, got)
	}
	if got.CLIAllowlistJSON != `["cargo","rustc"]` {
		t.Fatalf("CLIAllowlistJSON = %q, want the persisted array", got.CLIAllowlistJSON)
	}
}

// TestSkillsRepository_EnabledCLIAllowlist proves the runtime gate query: the
// union of ENABLED skills' allowlists, with disabled skills excluded.
func TestSkillsRepository_EnabledCLIAllowlist(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	ctx := context.Background()

	rust := makeTestSkill("sk-rust", "rust-cli", "structured")
	rust.CLIAllowlistJSON = `["cargo","rustc"]`
	mustUpsert(t, repo, rust)

	goSkill := makeTestSkill("sk-go", "go-cli", "structured")
	goSkill.CLIAllowlistJSON = `["go","gofmt"]`
	mustUpsert(t, repo, goSkill)

	// Disabled skill: its grant must NOT appear in the union.
	disabled := makeTestSkill("sk-dis", "danger-cli", "structured")
	disabled.Enabled = false
	disabled.CLIAllowlistJSON = `["rm"]`
	mustUpsert(t, repo, disabled)

	allow, err := repo.EnabledCLIAllowlist(ctx)
	if err != nil {
		t.Fatalf("EnabledCLIAllowlist: %v", err)
	}
	for _, want := range []string{"cargo", "rustc", "go", "gofmt"} {
		if _, ok := allow[want]; !ok {
			t.Fatalf("expected %q in union allowlist, got %v", want, keys(allow))
		}
	}
	if _, ok := allow["rm"]; ok {
		t.Fatalf("disabled skill's grant %q must not be in the union", "rm")
	}
}

// TestSkillsRepository_EnabledCLIAllowlist_SkipsMalformed proves a single
// malformed allowlist row never widens (or aborts) the gate.
func TestSkillsRepository_EnabledCLIAllowlist_SkipsMalformed(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	ctx := context.Background()

	good := makeTestSkill("sk-good", "good-cli", "structured")
	good.CLIAllowlistJSON = `["cargo"]`
	mustUpsert(t, repo, good)

	bad := makeTestSkill("sk-bad", "bad-cli", "structured")
	bad.CLIAllowlistJSON = `{not json}`
	mustUpsert(t, repo, bad)

	allow, err := repo.EnabledCLIAllowlist(ctx)
	if err != nil {
		t.Fatalf("EnabledCLIAllowlist: %v", err)
	}
	if _, ok := allow["cargo"]; !ok {
		t.Fatalf("good row's grant lost; allow=%v", keys(allow))
	}
	if len(allow) != 1 {
		t.Fatalf("malformed row leaked entries: %v", keys(allow))
	}
}

func mustUpsert(t *testing.T, repo *SkillsRepository, row SkillRow) {
	t.Helper()
	if err := repo.Upsert(context.Background(), row); err != nil {
		t.Fatalf("Upsert %q: %v", row.Name, err)
	}
}

func keys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
