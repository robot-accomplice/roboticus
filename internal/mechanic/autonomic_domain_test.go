package mechanic

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
)

// seedResourceDiag inserts one turn_diagnostics row with the given diagnosis and a
// resource snapshot carrying the given swap% and total RAM.
func seedResourceDiag(t *testing.T, store *db.Store, id, diagnosis string, swapPct float64, ramBytes uint64) {
	t.Helper()
	snap, err := json.Marshal(hostresources.Snapshot{SwapUsedPercent: swapPct, MemoryTotalBytes: ramBytes})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turn_diagnostics (id, turn_id, primary_diagnosis, resource_snapshot_json) VALUES (?, ?, ?, ?)`,
		id, id, diagnosis, string(snap)); err != nil {
		t.Fatalf("seed turn_diagnostics: %v", err)
	}
}

// The autonomic domain closes the loop end to end: it CONCLUDES memory saturation from
// recorded turn_diagnostics, RECOMMENDS a bounded ctx_size reduction (propose), and ACTS
// on it (apply writes the config). It stays quiet when the host is healthy.
func TestAutonomicDomain(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "autonomic.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	// Config pins an explicit 16384 window (so the effective size is deterministic,
	// independent of the test host's real RAM), plus a matching TOML file to rewrite.
	cfg := core.DefaultConfig()
	cfg.Models.LocalChatHost.CtxSize = 16384
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[models.local_chat_host]\nctx_size = 16384\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	dom := autonomicDomain{store: store, cfg: &cfg, path: path}

	// Healthy host: no instability recorded -> no conclusion, nothing proposed.
	seedResourceDiag(t, store, "ok1", "guard_retry_recovered", 0, 16<<30)
	rep, err := dom.Repair(ctx, false)
	if err != nil {
		t.Fatalf("healthy repair: %v", err)
	}
	if len(rep.Proposed) != 0 || len(rep.Applied) != 0 {
		t.Fatalf("healthy host must produce no action, got %+v", rep)
	}

	// Sustained saturation: several instability turns with real swap.
	for _, id := range []string{"s1", "s2", "s3", "s4"} {
		seedResourceDiag(t, store, id, llm.DiagnosisLocalModelResourceInstability, 70, 16<<30)
	}

	// PROPOSE (apply=false): one proposal naming the reduction, nothing written.
	rep, err = dom.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose repair: %v", err)
	}
	if len(rep.Proposed) != 1 || len(rep.Applied) != 0 {
		t.Fatalf("saturation must PROPOSE (not apply), got %+v", rep)
	}
	if !strings.Contains(rep.Proposed[0].Summary, "16384 -> 14336") {
		t.Fatalf("proposal must name the one-step reduction, got %q", rep.Proposed[0].Summary)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "14336") {
		t.Fatal("propose must not write the config")
	}

	// APPLY (apply=true): the config file is rewritten to the reduced window.
	rep, err = dom.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply repair: %v", err)
	}
	if len(rep.Applied) != 1 {
		t.Fatalf("apply must record an applied action, got %+v", rep)
	}
	if rep.Applied[0].Reversal == "" || !strings.Contains(rep.Applied[0].Reversal, "restore") {
		t.Fatalf("applied action must carry a restore reversal (Rule 14), got %q", rep.Applied[0].Reversal)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "ctx_size = 14336") {
		t.Fatalf("apply must rewrite ctx_size to 14336, file:\n%s", raw)
	}
}
