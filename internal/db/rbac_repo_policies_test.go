package db

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// InstallPresetPolicy is the single home for the "seed a preset's tool policy" step
// shared by the CLI, the /grant handler, and the dashboard. It must: seed the policy
// for a preset with none, KEEP an operator's existing customization, and no-op for a
// base role. ListRoleToolPolicies must then surface exactly the stored policies.
func TestInstallPresetPolicyAndList(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "policies.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repo := NewRBACRepository(store)
	ctx := context.Background()

	// A base role is a no-op success — no policy row created.
	if out, err := repo.InstallPresetPolicy(ctx, core.RolePeer, "tester"); err != nil || out != PresetPolicyNotAPreset {
		t.Fatalf("base role: out=%v err=%v, want PresetPolicyNotAPreset", out, err)
	}

	// First install of a preset seeds its starting policy.
	if out, err := repo.InstallPresetPolicy(ctx, "assistant", "tester"); err != nil || out != PresetPolicyInstalled {
		t.Fatalf("assistant first install: out=%v err=%v, want PresetPolicyInstalled", out, err)
	}
	pol, err := repo.GetRoleToolPolicy(ctx, "assistant")
	if err != nil || pol == nil || !pol.DeniesTool("bash") {
		t.Fatalf("assistant policy after install: pol=%+v err=%v", pol, err)
	}

	// An operator customization is NOT clobbered by a re-grant of the same preset.
	if err := repo.SetRoleToolPolicy(ctx, "assistant", core.RoleToolPolicyDeny, []string{"bash", "write_file"}, "operator"); err != nil {
		t.Fatalf("customize: %v", err)
	}
	if out, err := repo.InstallPresetPolicy(ctx, "assistant", "tester"); err != nil || out != PresetPolicyKeptExisting {
		t.Fatalf("re-install over customization: out=%v err=%v, want PresetPolicyKeptExisting", out, err)
	}
	pol, _ = repo.GetRoleToolPolicy(ctx, "assistant")
	if pol == nil || !pol.DeniesTool("write_file") {
		t.Fatalf("customization must be preserved, got %+v", pol)
	}

	// ListRoleToolPolicies surfaces exactly the stored policies (assistant only so far),
	// ordered by role.
	if _, err := repo.InstallPresetPolicy(ctx, "read-only", "tester"); err != nil {
		t.Fatalf("read-only install: %v", err)
	}
	list, err := repo.ListRoleToolPolicies(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 || list[0].Role != "assistant" || list[1].Role != "read-only" {
		t.Fatalf("ListRoleToolPolicies = %+v, want [assistant, read-only] ordered", list)
	}
}
