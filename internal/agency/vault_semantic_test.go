package agency

import (
	"context"
	"math"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// These are INTERNAL (package agency) tests so they can inject the unexported
// agencyEmbedder seam via SetEmbedder, mirroring the consumer-declared
// vaultSearch/openLoopSource convention (the external vault_provider_test.go
// suite proves the lexical contract and is preserved unchanged).

// semFakeVault is a deterministic stand-in for the lexical search pre-filter.
type semFakeVault struct {
	byTerm map[string][]VaultNote
}

func (f *semFakeVault) SearchVault(query string, limit int) []VaultNote {
	notes := f.byTerm[strings.ToLower(query)]
	if limit > 0 && len(notes) > limit {
		return notes[:limit]
	}
	return notes
}

type semFakeLoops struct {
	loops []core.AgencyMemoryRow
}

func (f *semFakeLoops) OpenLoops(ctx context.Context) ([]core.AgencyMemoryRow, error) {
	return f.loops, nil
}

// stubEmbedder maps an exact text to a controlled vector, so a test can dial the
// cosine between any (loop, note) pair without a real embedding model. Texts not
// in the map return a zero-length vector, modelling an embed miss.
type stubEmbedder struct {
	vecs map[string][]float32
}

func (s *stubEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	return s.vecs[strings.TrimSpace(text)], nil
}

func semVaultCfg() core.AgencyConfig {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AllowedScopes = append(cfg.AllowedScopes, "vault")
	return cfg
}

// unitAtCosine returns a 2-vector whose cosine with {1,0} equals cos, so a test
// can land a note exactly at or just below the threshold.
func unitAtCosine(cos float64) []float32 {
	return []float32{float32(cos), float32(math.Sqrt(1 - cos*cos))}
}

func semProvider(vault vaultSearch, loops openLoopSource, emb agencyEmbedder) *VaultProvider {
	p := NewVaultProvider(vault, loops)
	p.SetEmbedder(emb)
	return p
}

// Test 1 — the headline semantic win: a note SEMANTICALLY related to the loop
// (high cosine) but with LOW lexical overlap is now proposed. The note is
// reachable through ONE shared salient term used as the lexical pre-filter; its
// title/snippet share almost no words with the loop, so the proposal is earned
// semantically, not by term overlap.
func TestVaultProvider_SemanticSurfacesParaphrase(t *testing.T) {
	ctx := context.Background()
	loop := core.AgencyMemoryRow{ID: "wm-1", EntryType: "unresolved_question",
		Content: "How should the embedder provisioning fallback behave?", Importance: 8}
	loops := &semFakeLoops{loops: []core.AgencyMemoryRow{loop}}

	note := VaultNote{Title: "Model weight bootstrapping tiers", Path: "notes/boot.md",
		Snippet: "what to do when the local vector model is missing"}
	vault := &semFakeVault{byTerm: map[string][]VaultNote{"embedder": {note}}}

	emb := &stubEmbedder{vecs: map[string][]float32{
		strings.TrimSpace(loop.Content): {1, 1, 0},
		noteEmbedText(note):             {1, 1, 0}, // cosine 1.0 with loop
	}}

	got, err := semProvider(vault, loops, emb).Candidates(ctx, semVaultCfg())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("semantic match should propose the paraphrase note, got %d: %#v", len(got), got)
	}
	if !strings.Contains(got[0].Summary, "Model weight bootstrapping tiers") {
		t.Fatalf("proposed wrong note: %q", got[0].Summary)
	}
}

// Test 2 — lexical false positive rejected: a note with incidental term overlap
// (reachable via a shared salient term) but LOW semantic similarity (below the
// threshold) is NOT proposed.
func TestVaultProvider_SemanticRejectsIncidentalOverlap(t *testing.T) {
	ctx := context.Background()
	loop := core.AgencyMemoryRow{ID: "wm-1", EntryType: "unresolved_question",
		Content: "How should the embedder provisioning fallback behave?", Importance: 8}
	loops := &semFakeLoops{loops: []core.AgencyMemoryRow{loop}}

	note := VaultNote{Title: "Embedder team offsite lunch menu", Path: "notes/lunch.md",
		Snippet: "tacos and salad for the embedder team picnic"}
	vault := &semFakeVault{byTerm: map[string][]VaultNote{"embedder": {note}}}

	emb := &stubEmbedder{vecs: map[string][]float32{
		strings.TrimSpace(loop.Content): {1, 0, 0},
		noteEmbedText(note):             {0, 1, 0}, // orthogonal → cosine 0
	}}

	got, err := semProvider(vault, loops, emb).Candidates(ctx, semVaultCfg())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("incidental-overlap note must be rejected by the semantic gate, got %d: %#v", len(got), got)
	}
}

// Test 3 — nil embedder behaves exactly as the current lexical provider.
func TestVaultProvider_NilEmbedderIsLexical(t *testing.T) {
	ctx := context.Background()
	loop := core.AgencyMemoryRow{ID: "wm-1", EntryType: "unresolved_question",
		Content: "How should the embedder provisioning fallback behave?", Importance: 8}
	loops := &semFakeLoops{loops: []core.AgencyMemoryRow{loop}}
	note := VaultNote{Title: "Anything", Path: "notes/x.md", Snippet: "irrelevant"}
	vault := &semFakeVault{byTerm: map[string][]VaultNote{"embedder": {note}}}

	got, err := NewVaultProvider(vault, loops).Candidates(ctx, semVaultCfg())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("nil embedder must keep lexical match, got %d", len(got))
	}
}

// Test 4a — threshold boundary: a note exactly at the threshold is proposed; one
// just below is not.
func TestVaultProvider_SemanticThresholdBoundary(t *testing.T) {
	ctx := context.Background()
	loop := core.AgencyMemoryRow{ID: "wm-1", EntryType: "plan", Content: "embedder calibration", Importance: 8}
	loops := &semFakeLoops{loops: []core.AgencyMemoryRow{loop}}

	atNote := VaultNote{Title: "at threshold", Path: "notes/at.md"}
	belowNote := VaultNote{Title: "below threshold", Path: "notes/below.md"}
	vault := &semFakeVault{byTerm: map[string][]VaultNote{"embedder": {atNote, belowNote}}}

	below := VaultSemanticSimilarityThreshold - 0.05
	emb := &stubEmbedder{vecs: map[string][]float32{
		"embedder calibration":   {1, 0},
		noteEmbedText(atNote):    unitAtCosine(VaultSemanticSimilarityThreshold),
		noteEmbedText(belowNote): unitAtCosine(below),
	}}

	got, err := semProvider(vault, loops, emb).Candidates(ctx, semVaultCfg())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	// AgencyVaultNotesPerLoop caps to 1; the at-threshold note must survive, the
	// below-threshold note must be rejected.
	if len(got) != 1 {
		t.Fatalf("threshold boundary: want exactly 1 (at-threshold), got %d: %#v", len(got), got)
	}
	if !strings.Contains(got[0].Summary, "at threshold") {
		t.Fatalf("threshold boundary surfaced the wrong note: %q", got[0].Summary)
	}
}

// Test 4b — semantic match preserves read-only / propose-only invariants, the
// scope gate, and the same candidate id/shape.
func TestVaultProvider_SemanticPreservesInvariants(t *testing.T) {
	ctx := context.Background()
	loop := core.AgencyMemoryRow{ID: "wm-1", EntryType: "unresolved_question",
		Content: "embedder calibration", Importance: 8}
	loops := &semFakeLoops{loops: []core.AgencyMemoryRow{loop}}
	note := VaultNote{Title: "Calibration runbook", Path: "notes/cal.md"}
	vault := &semFakeVault{byTerm: map[string][]VaultNote{"embedder": {note}}}
	emb := &stubEmbedder{vecs: map[string][]float32{
		"embedder calibration": {1, 0},
		noteEmbedText(note):    {1, 0}, // cosine 1.0
	}}

	cfgNoScope := core.DefaultConfig().Agency
	cfgNoScope.Enabled = true
	cfgNoScope.AgencyLevel = core.AgencyLevelAggressive
	if got, _ := semProvider(vault, loops, emb).Candidates(ctx, cfgNoScope); len(got) != 0 {
		t.Fatalf("scope gate must exclude vault candidates, got %d", len(got))
	}

	got, err := semProvider(vault, loops, emb).Candidates(ctx, semVaultCfg())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 candidate, got %d", len(got))
	}
	c := got[0]
	if !IsReadOnlyActionClass(c.ActionClass) || !HasExecutor(c.ActionClass) {
		t.Fatalf("semantic match must keep read-only observe with executor: %q", c.ActionClass)
	}
	if c.RequiresWrite || c.ExternalEffect || c.Destructive || c.CredentialSensitive || c.Financial || c.PrivacySensitive {
		t.Fatalf("semantic match must carry no write/external/sensitive flags: %#v", c)
	}
	if !strings.HasPrefix(c.ID, "vault-observe-wm-1-") {
		t.Fatalf("candidate ID = %q, want vault-observe-wm-1-<hash>", c.ID)
	}
}
