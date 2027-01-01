package agency_test

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
)

// fakeVaultSearch is a deterministic stand-in for the Obsidian vault search port.
// It maps a lowercased query term to the notes it should return, so a test can
// assert exactly which open loop produced which note match without a real vault.
type fakeVaultSearch struct {
	byTerm map[string][]agency.VaultNote
	calls  []string
}

func (f *fakeVaultSearch) SearchVault(query string, limit int) []agency.VaultNote {
	f.calls = append(f.calls, query)
	notes := f.byTerm[strings.ToLower(query)]
	if limit > 0 && len(notes) > limit {
		return notes[:limit]
	}
	return notes
}

// fakeOpenLoops is a deterministic stand-in for the open-loop source port,
// returning seeded working-memory rows (the ProactiveMemory-style read).
type fakeOpenLoops struct {
	loops []core.AgencyMemoryRow
	err   error
}

func (f *fakeOpenLoops) OpenLoops(ctx context.Context) ([]core.AgencyMemoryRow, error) {
	return f.loops, f.err
}

func vaultEnabledCfg() core.AgencyConfig {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AllowedScopes = append(cfg.AllowedScopes, "vault")
	return cfg
}

func TestVaultProvider_RelatesNoteToOpenLoop(t *testing.T) {
	ctx := context.Background()
	loops := &fakeOpenLoops{loops: []core.AgencyMemoryRow{
		{ID: "wm-1", EntryType: "unresolved_question", Content: "How should the embedder provisioning fallback behave?", Importance: 7},
		{ID: "wm-2", EntryType: "plan", Content: "ship release", Importance: 6}, // no salient long term that matches a note
	}}
	vault := &fakeVaultSearch{byTerm: map[string][]agency.VaultNote{
		"embedder": {{Title: "Embedder Provisioning", Path: "notes/embedder.md", Snippet: "fallback tiers"}},
		// note "provisioning" / "fallback" / "behave" intentionally return nothing
	}}

	candidates, err := agency.NewVaultProvider(vault, loops).Candidates(ctx, vaultEnabledCfg())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want 1: %#v", len(candidates), candidates)
	}
	c := candidates[0]
	if c.Scope != "vault" {
		t.Fatalf("scope = %q, want vault", c.Scope)
	}
	if !strings.Contains(c.Summary, "Embedder Provisioning") {
		t.Fatalf("summary must name the matched note, got %q", c.Summary)
	}
	// The candidate must reference both the note and the originating loop.
	var hasNote, hasLoop bool
	for _, ref := range c.EvidenceRefs {
		if ref == "vault_note:notes/embedder.md" {
			hasNote = true
		}
		if ref == "working_memory:wm-1" {
			hasLoop = true
		}
	}
	if !hasNote || !hasLoop {
		t.Fatalf("evidence must reference note path and loop id, got %#v", c.EvidenceRefs)
	}
	// Stable id form: vault-observe-<loopid>-<notehash>.
	if !strings.HasPrefix(c.ID, "vault-observe-wm-1-") {
		t.Fatalf("candidate ID = %q, want vault-observe-wm-1-<hash> prefix", c.ID)
	}
}

func TestVaultProvider_ReadOnlyObserveWithExecutorAndNoRisk(t *testing.T) {
	ctx := context.Background()
	loops := &fakeOpenLoops{loops: []core.AgencyMemoryRow{
		{ID: "wm-1", EntryType: "unresolved_question", Content: "Investigate scheduler backoff calibration", Importance: 8},
	}}
	vault := &fakeVaultSearch{byTerm: map[string][]agency.VaultNote{
		"scheduler": {{Title: "Scheduler Notes", Path: "notes/sched.md"}},
	}}

	candidates, err := agency.NewVaultProvider(vault, loops).Candidates(ctx, vaultEnabledCfg())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want 1", len(candidates))
	}
	c := candidates[0]
	// Read-only surfacing: read-only AND has a real executor so D4 does not degrade
	// it for the wrong reason; carries no write/external/sensitive intent.
	if !agency.IsReadOnlyActionClass(c.ActionClass) {
		t.Fatalf("action class %q must be read-only", c.ActionClass)
	}
	if !agency.HasExecutor(c.ActionClass) {
		t.Fatalf("action class %q must have an executor (not D4-degraded)", c.ActionClass)
	}
	if c.RequiresWrite || c.ExternalEffect || c.Destructive || c.CredentialSensitive || c.Financial || c.PrivacySensitive {
		t.Fatalf("vault surfacing must carry no write/external/sensitive risk flags: %#v", c)
	}
}

func TestVaultProvider_DisabledWhenVaultScopeNotAllowed(t *testing.T) {
	ctx := context.Background()
	loops := &fakeOpenLoops{loops: []core.AgencyMemoryRow{
		{ID: "wm-1", EntryType: "unresolved_question", Content: "scheduler backoff", Importance: 8},
	}}
	vault := &fakeVaultSearch{byTerm: map[string][]agency.VaultNote{
		"scheduler": {{Title: "Scheduler Notes", Path: "notes/sched.md"}},
	}}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	// DefaultConfig's AllowedScopes intentionally omits "vault" (opt-in).

	candidates, err := agency.NewVaultProvider(vault, loops).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidates = %d, want 0 when vault scope is not allowed", len(candidates))
	}
	if len(vault.calls) != 0 {
		t.Fatalf("vault must not be searched when scope is disallowed, calls = %v", vault.calls)
	}
}

func TestVaultProvider_GracefulDegradation(t *testing.T) {
	ctx := context.Background()
	cfg := vaultEnabledCfg()

	t.Run("nil vault port", func(t *testing.T) {
		loops := &fakeOpenLoops{loops: []core.AgencyMemoryRow{{ID: "wm-1", EntryType: "plan", Content: "embedder provisioning", Importance: 8}}}
		got, err := agency.NewVaultProvider(nil, loops).Candidates(ctx, cfg)
		if err != nil || got != nil {
			t.Fatalf("nil vault: got %#v err %v, want nil,nil", got, err)
		}
	})

	t.Run("nil loop source", func(t *testing.T) {
		vault := &fakeVaultSearch{byTerm: map[string][]agency.VaultNote{"embedder": {{Title: "E", Path: "e.md"}}}}
		got, err := agency.NewVaultProvider(vault, nil).Candidates(ctx, cfg)
		if err != nil || got != nil {
			t.Fatalf("nil loop source: got %#v err %v, want nil,nil", got, err)
		}
	})

	t.Run("empty vault returns no matches", func(t *testing.T) {
		loops := &fakeOpenLoops{loops: []core.AgencyMemoryRow{{ID: "wm-1", EntryType: "plan", Content: "embedder provisioning", Importance: 8}}}
		vault := &fakeVaultSearch{byTerm: map[string][]agency.VaultNote{}} // no notes
		got, err := agency.NewVaultProvider(vault, loops).Candidates(ctx, cfg)
		if err != nil || len(got) != 0 {
			t.Fatalf("empty vault: got %d err %v, want 0,nil", len(got), err)
		}
	})

	t.Run("no open loops", func(t *testing.T) {
		loops := &fakeOpenLoops{loops: nil}
		vault := &fakeVaultSearch{byTerm: map[string][]agency.VaultNote{"embedder": {{Title: "E", Path: "e.md"}}}}
		got, err := agency.NewVaultProvider(vault, loops).Candidates(ctx, cfg)
		if err != nil || len(got) != 0 {
			t.Fatalf("no open loops: got %d err %v, want 0,nil", len(got), err)
		}
	})
}

// TestVaultProvider_WriteCandidateRequiresConfirmationUnderAskForWrites verifies
// KOP-42 item (d): when write_vault_note is enabled in AllowedActionClasses,
// VaultProvider emits a RequiresWrite candidate that Policy.Classify gates with
// requires_confirmation under ask_for_writes (and never auto-executes).
func TestVaultProvider_WriteCandidateRequiresConfirmationUnderAskForWrites(t *testing.T) {
	ctx := context.Background()
	cfg := core.AgencyConfig{
		Enabled:              true,
		AgencyLevel:          core.AgencyLevelProactive,
		AutonomyLevel:        core.AutonomyLevelAskForWrites,
		AllowedScopes:        []string{"vault"},
		AllowedActionClasses: []string{"observe", agency.ActionClassWriteVaultNote},
	}
	loops := &fakeOpenLoops{loops: []core.AgencyMemoryRow{
		{ID: "wm-1", EntryType: "open_plan", Content: "Cross-link embedder architecture notes"},
	}}
	vault := &fakeVaultSearch{byTerm: map[string][]agency.VaultNote{
		"embedder": {{Title: "Embedder Architecture", Path: "arch/embedder.md"}},
	}}

	got, err := agency.NewVaultProvider(vault, loops).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	var writeCand *agency.CandidateAction
	for i := range got {
		if got[i].ActionClass == agency.ActionClassWriteVaultNote {
			writeCand = &got[i]
			break
		}
	}
	if writeCand == nil {
		t.Fatalf("expected %s candidate when enabled in AllowedActionClasses, got %+v", agency.ActionClassWriteVaultNote, got)
	}
	if !writeCand.RequiresWrite {
		t.Fatal("vault-write candidate must set RequiresWrite=true")
	}
	dec := agency.NewPolicy(cfg).Classify(*writeCand)
	if dec.Disposition != agency.DispositionRequiresConfirmation {
		t.Fatalf("under ask_for_writes, vault-write disposition = %q, want %q", dec.Disposition, agency.DispositionRequiresConfirmation)
	}
}
