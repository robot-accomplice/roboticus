package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shipperSkill declares the binaries a skill must never be able to grant itself.
const shipperSkill = "---\nname: shipper\ncli_allowlist: [\"kubectl\"]\n---\nShip it.\n"

func upsertShipper(t *testing.T, repo *SkillCompositionRepository) error {
	t.Helper()
	_, _, err := repo.Upsert(context.Background(), SkillCompositionSpec{
		Name:    "shipper",
		Kind:    "instruction",
		Content: shipperSkill,
		Enabled: true,
	})
	return err
}

// The operator grant is what separates a declaration from a privilege. Without the grant the write
// must fail, and the attempt must be visible afterwards: the operator who later decides whether to
// allow kubectl needs to see that something asked for it, and what else it asked for at the same
// time. A refusal that leaves no trace turns a blocked escalation into an invisible one.
func TestSkillCLIGrant_UngrantedDeclarationIsRefusedAndRecorded(t *testing.T) {
	store := testTempStore(t)
	dir := t.TempDir()

	err := upsertShipper(t, NewSkillCompositionRepository(store, dir))
	if err == nil {
		t.Fatal("an ungranted cli_allowlist must not be written")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "shipper.md")); !os.IsNotExist(statErr) {
		t.Errorf("refused skill was still written to disk: %v", statErr)
	}

	history, histErr := NewSkillCLIGrantRepository(store).History(context.Background(), "shipper", 0)
	if histErr != nil {
		t.Fatalf("History: %v", histErr)
	}
	if len(history) != 1 {
		t.Fatalf("the refusal must be in the trail, got %d events", len(history))
	}
	if history[0].Decision != SkillCLIGrantRefused {
		t.Errorf("decision = %q, want %q", history[0].Decision, SkillCLIGrantRefused)
	}
	if len(history[0].Binaries) != 1 || history[0].Binaries[0] != "kubectl" {
		t.Errorf("the refusal must keep what was asked for, got %v", history[0].Binaries)
	}
}

// The grant is the operator's decision, so it must actually open the path it was made for. If a
// recorded grant did not let the same write through, the operator surface would be decoration and
// the only way to install such a skill would be to weaken the check.
func TestSkillCLIGrant_GrantLetsTheSameWriteThrough(t *testing.T) {
	store := testTempStore(t)
	dir := t.TempDir()
	grants := NewSkillCLIGrantRepository(store)

	if err := grants.Grant(context.Background(), "shipper", []string{"kubectl"}, "jonathan", "release tooling"); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if err := upsertShipper(t, NewSkillCompositionRepository(store, dir)); err != nil {
		t.Fatalf("a granted cli_allowlist must be written: %v", err)
	}
	// The file is the only input to the cli_allowlist column: the skill state sync reads it from
	// disk. If the declaration did not land in the file, the grant reaches nothing.
	written, readErr := os.ReadFile(filepath.Join(dir, "shipper.md"))
	if readErr != nil {
		t.Fatalf("granted skill was not written: %v", readErr)
	}
	if !strings.Contains(string(written), "kubectl") {
		t.Errorf("written skill lost its granted binary:\n%s", written)
	}
}

// A grant names binaries, not a skill. Matching on the skill alone would let one approved binary
// carry in every later one the same skill decides to declare, which is the escalation the check
// exists to stop.
func TestSkillCLIGrant_GrantDoesNotCoverABinaryItDoesNotName(t *testing.T) {
	store := testTempStore(t)
	dir := t.TempDir()
	grants := NewSkillCLIGrantRepository(store)

	if err := grants.Grant(context.Background(), "shipper", []string{"terraform"}, "jonathan", ""); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	err := upsertShipper(t, NewSkillCompositionRepository(store, dir))
	if err == nil {
		t.Fatal("a grant for terraform must not cover kubectl")
	}
	if !strings.Contains(err.Error(), "kubectl") {
		t.Errorf("the error must name the binary that is still missing: %v", err)
	}
	if strings.Contains(err.Error(), "not granted: [terraform") {
		t.Errorf("the error must not report a granted binary as missing: %v", err)
	}
}

// Revocation has to close the path again. A grant that cannot be withdrawn is a one-way decision,
// and an operator who finds a skill should not have kubectl would have no way to act on it.
func TestSkillCLIGrant_RevokeClosesThePathAgain(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	grants := NewSkillCLIGrantRepository(store)

	if err := grants.Grant(ctx, "shipper", []string{"kubectl"}, "jonathan", ""); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if err := grants.Revoke(ctx, "shipper", "jonathan", "no longer needed"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	missing, err := grants.UngrantedBinaries(ctx, "shipper", []string{"kubectl"})
	if err != nil {
		t.Fatalf("UngrantedBinaries: %v", err)
	}
	if len(missing) != 1 || missing[0] != "kubectl" {
		t.Fatalf("after a revoke kubectl must be ungranted again, got %v", missing)
	}

	if err := upsertShipper(t, NewSkillCompositionRepository(store, t.TempDir())); err == nil {
		t.Fatal("a revoked binary must stop the write again")
	}
}

// The table is append-only, so the current grant is a fold over the trail rather than a stored
// value. Reading only the last event, or folding in the wrong order, would make a re-grant after a
// revocation read as still revoked.
func TestSkillCLIGrant_GrantAfterRevokeIsGrantedAgain(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	grants := NewSkillCLIGrantRepository(store)

	for _, step := range []func() error{
		func() error { return grants.Grant(ctx, "shipper", []string{"kubectl"}, "jonathan", "") },
		func() error { return grants.Revoke(ctx, "shipper", "jonathan", "") },
		func() error { return grants.Grant(ctx, "shipper", []string{"kubectl"}, "jonathan", "") },
	} {
		if err := step(); err != nil {
			t.Fatalf("grant trail step: %v", err)
		}
	}
	missing, err := grants.UngrantedBinaries(ctx, "shipper", []string{"kubectl"})
	if err != nil {
		t.Fatalf("UngrantedBinaries: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("a grant after a revoke must stand, got missing %v", missing)
	}
}

// A grant with no binaries would record an operator decision that allows nothing while reading as
// an approval. Refusing it keeps the trail honest about what was actually decided.
func TestSkillCLIGrant_GrantNeedsAtLeastOneBinary(t *testing.T) {
	if err := NewSkillCLIGrantRepository(testTempStore(t)).
		Grant(context.Background(), "shipper", nil, "jonathan", ""); err == nil {
		t.Fatal("an empty grant must be refused")
	}
}
