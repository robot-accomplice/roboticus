package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// concludeToolBloat fires only on a sustained tool surface above the lean base, and never
// when top_k is already lean. These cases pin the CONCLUDE + RECOMMEND contract.
func TestConcludeToolBloat(t *testing.T) {
	bloated := []int{12, 14, 11, 13, 10, 15} // 6 turns >= 10 tools

	// Sustained bloat with a raised top_k -> recommend reducing to the lean base.
	rec := concludeToolBloat(bloated, 15, core.LeanToolSearchTopK)
	if rec == nil || rec.ProposedTopK != core.LeanToolSearchTopK || rec.CurrentTopK != 15 {
		t.Fatalf("sustained bloat must recommend top_k -> lean base, got %+v", rec)
	}
	if rec.ReasonCode != toolBloatReason || rec.Evidence == "" {
		t.Fatalf("recommendation must carry reason + evidence, got %+v", rec)
	}

	// Already lean (top_k == base): nothing to trim, even under high counts.
	if concludeToolBloat(bloated, core.LeanToolSearchTopK, core.LeanToolSearchTopK) != nil {
		t.Fatal("a lean top_k must never be reduced further")
	}

	// Raised top_k but the surface is NOT sustained-high -> no conclusion.
	lean := []int{3, 4, 3, 12, 3, 4}
	if concludeToolBloat(lean, 15, core.LeanToolSearchTopK) != nil {
		t.Fatal("occasional high tool counts must not conclude bloat")
	}
}

// The tool-bloat domain closes the loop: CONCLUDE from recorded request_tools, PROPOSE the
// top_k reduction, and ACT (apply writes the config) only when confirmed.
func TestToolBloatDomain(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "toolbloat.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	cfg := core.DefaultConfig()
	cfg.ToolSearch.TopK = 15
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[tool_search]\ntop_k = 15\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	dom := toolBloatDomain{store: store, cfg: &cfg, path: path}

	// Lean history -> no proposal.
	for i, n := range []int{3, 4, 3, 3} {
		seedToolCount(t, store, "lean", i, n)
	}
	rep, err := dom.Repair(ctx, false)
	if err != nil {
		t.Fatalf("lean repair: %v", err)
	}
	if len(rep.Proposed) != 0 || len(rep.Applied) != 0 {
		t.Fatalf("lean history must produce no action, got %+v", rep)
	}

	// Sustained bloat.
	for i, n := range []int{12, 13, 11, 14, 10, 12} {
		seedToolCount(t, store, "bloat", i, n)
	}

	// PROPOSE.
	rep, err = dom.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	if len(rep.Proposed) != 1 || !strings.Contains(rep.Proposed[0].Summary, "15 -> 3") {
		t.Fatalf("bloat must PROPOSE a top_k reduction to the base, got %+v", rep)
	}

	// APPLY.
	rep, err = dom.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(rep.Applied) != 1 {
		t.Fatalf("apply must record an applied action, got %+v", rep)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "top_k = 3") {
		t.Fatalf("apply must rewrite top_k to 3, file:\n%s", raw)
	}
}

func seedToolCount(t *testing.T, store *db.Store, tag string, i, n int) {
	t.Helper()
	id := tag + string(rune('a'+i))
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turn_diagnostics (id, turn_id, request_tools) VALUES (?, ?, ?)`, id, id, n); err != nil {
		t.Fatalf("seed turn_diagnostics: %v", err)
	}
}
