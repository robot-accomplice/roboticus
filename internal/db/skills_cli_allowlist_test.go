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
// union of ENABLED skills' allowlists, with disabled skills excluded. Every
// skill here is granted, because a declaration alone must never reach the gate.
func TestSkillsRepository_EnabledCLIAllowlist(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	ctx := context.Background()

	rust := makeTestSkill("sk-rust", "rust-cli", "structured")
	rust.CLIAllowlistJSON = `["cargo","rustc"]`
	mustUpsert(t, repo, rust)
	mustGrant(t, store, "rust-cli", "cargo", "rustc")

	goSkill := makeTestSkill("sk-go", "go-cli", "structured")
	goSkill.CLIAllowlistJSON = `["go","gofmt"]`
	mustUpsert(t, repo, goSkill)
	mustGrant(t, store, "go-cli", "go", "gofmt")

	// Disabled skill: its grant must NOT appear in the union.
	disabled := makeTestSkill("sk-dis", "danger-cli", "structured")
	disabled.Enabled = false
	disabled.CLIAllowlistJSON = `["rm"]`
	mustUpsert(t, repo, disabled)
	mustGrant(t, store, "danger-cli", "rm")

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
	mustGrant(t, store, "good-cli", "cargo")

	bad := makeTestSkill("sk-bad", "bad-cli", "structured")
	bad.CLIAllowlistJSON = `{not json}`
	mustUpsert(t, repo, bad)
	mustGrant(t, store, "bad-cli", "cargo")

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

// The column is not the authority. The skill state sync and the daemon inventory
// write cli_allowlist_json straight from the manifest on disk, so a skill the
// operator never granted - or one whose grant was revoked - still has binaries in
// that column. The gate must read the grant record, or a revocation would be a
// recorded decision with no effect on what runs.
func TestSkillsRepository_EnabledCLIAllowlist_NeedsAGrantAndHonoursRevoke(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	ctx := context.Background()

	row := makeTestSkill("sk-ship", "shipper", "structured")
	row.CLIAllowlistJSON = `["kubectl"]`
	mustUpsert(t, repo, row)

	allow, err := repo.EnabledCLIAllowlist(ctx)
	if err != nil {
		t.Fatalf("EnabledCLIAllowlist: %v", err)
	}
	if _, ok := allow["kubectl"]; ok {
		t.Fatal("an ungranted declaration in the column must not authorize the binary")
	}

	mustGrant(t, store, "shipper", "kubectl")
	if allow, err = repo.EnabledCLIAllowlist(ctx); err != nil {
		t.Fatalf("EnabledCLIAllowlist: %v", err)
	}
	if _, ok := allow["kubectl"]; !ok {
		t.Fatalf("granted binary missing from the gate: %v", keys(allow))
	}

	if err := NewSkillCLIGrantRepository(store).Revoke(ctx, "shipper", "jonathan", "no longer needed"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if allow, err = repo.EnabledCLIAllowlist(ctx); err != nil {
		t.Fatalf("EnabledCLIAllowlist: %v", err)
	}
	if _, ok := allow["kubectl"]; ok {
		t.Fatal("revoked binary still authorized; the revocation changed nothing that runs")
	}
}

// KOP-412 falsifiable check: editing a skill's body (changing content_hash) must
// invalidate its CLI grants and append a revoked event to the audit trail.
func TestSkillsRepository_EnabledCLIAllowlist_RevokesGrantWhenBodyChanges(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	grants := NewSkillCLIGrantRepository(store)
	ctx := context.Background()

	v1 := makeTestSkill("sk-ship", "shipper", "instruction")
	v1.ContentHash = "hash-v1"
	v1.CLIAllowlistJSON = `["kubectl"]`
	mustUpsert(t, repo, v1)
	mustGrant(t, store, "shipper", "kubectl")

	allow, err := repo.EnabledCLIAllowlist(ctx)
	if err != nil {
		t.Fatalf("EnabledCLIAllowlist (v1): %v", err)
	}
	if _, ok := allow["kubectl"]; !ok {
		t.Fatalf("v1 grant must authorize kubectl, got %v", keys(allow))
	}

	// Upsert the same skill name with a different body (new content hash).
	v2 := v1
	v2.ContentHash = "hash-v2"
	mustUpsert(t, repo, v2)

	allow, err = repo.EnabledCLIAllowlist(ctx)
	if err != nil {
		t.Fatalf("EnabledCLIAllowlist (v2): %v", err)
	}
	if _, ok := allow["kubectl"]; ok {
		t.Fatal("kubectl remained authorized after skill content hash changed (confused deputy)")
	}

	history, err := grants.History(ctx, "shipper", 0)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(history) < 2 || history[len(history)-1].Decision != SkillCLIGrantRevoked {
		t.Fatalf("expected trailing revoked audit event after content change, got %+v", history)
	}
}

// KOP-412 case 2: deleting a skill and creating a new skill with the same name
// must not let the new skill inherit the old grant.
func TestSkillsRepository_EnabledCLIAllowlist_DeleteRevokesGrantSoNewSkillCannotInherit(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	ctx := context.Background()

	old := makeTestSkill("sk-ship-1", "shipper", "instruction")
	old.ContentHash = "hash-old"
	old.CLIAllowlistJSON = `["kubectl"]`
	mustUpsert(t, repo, old)
	mustGrant(t, store, "shipper", "kubectl")

	if n, err := repo.DeleteByID(ctx, "sk-ship-1"); err != nil || n != 1 {
		t.Fatalf("DeleteByID = (%d, %v), want (1, nil)", n, err)
	}

	replacement := makeTestSkill("sk-ship-2", "shipper", "instruction")
	replacement.ContentHash = "hash-new"
	replacement.CLIAllowlistJSON = `["kubectl"]`
	mustUpsert(t, repo, replacement)

	allow, err := repo.EnabledCLIAllowlist(ctx)
	if err != nil {
		t.Fatalf("EnabledCLIAllowlist: %v", err)
	}
	if _, ok := allow["kubectl"]; ok {
		t.Fatal("replacement skill inherited CLI grant from deleted skill with the same name")
	}
}

// KOP-412 read-time defense-in-depth: even if skills.content_hash changes out of
// band (bypassing SkillsRepository.Upsert), GrantedBinaries rejects hash mismatches.
func TestSkillCLIGrantRepository_GrantedBinariesRejectsHashMismatchDirectly(t *testing.T) {
	store := testTempStore(t)
	repo := NewSkillsRepository(store)
	grants := NewSkillCLIGrantRepository(store)
	ctx := context.Background()

	row := makeTestSkill("sk-direct", "shipper", "instruction")
	row.ContentHash = "hash-approved"
	row.CLIAllowlistJSON = `["kubectl"]`
	mustUpsert(t, repo, row)
	mustGrant(t, store, "shipper", "kubectl")

	if _, err := store.ExecContext(ctx, `UPDATE skills SET content_hash = 'hash-tampered' WHERE name = 'shipper'`); err != nil {
		t.Fatalf("out-of-band update: %v", err)
	}

	got, err := grants.GrantedBinaries(ctx, "shipper")
	if err != nil {
		t.Fatalf("GrantedBinaries: %v", err)
	}
	if got["kubectl"] {
		t.Fatal("GrantedBinaries must treat a content_hash mismatch as not granted")
	}
}

func mustGrant(t *testing.T, store Querier, skill string, binaries ...string) {
	t.Helper()
	if err := NewSkillCLIGrantRepository(store).Grant(
		context.Background(), skill, binaries, "tester", "test fixture"); err != nil {
		t.Fatalf("Grant %q: %v", skill, err)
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
