package mechanic

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// This file is an ADVERSARIAL point-test suite for the v1.4.0 mechanic-autonomic ACT guard:
// a propose-only domain (autonomic ctx_size reduction, tool-bloat top_k reduction) must NEVER
// write the operator's config on the heartbeat path. The single choke point is
// RunMechanic/shouldApply: a TierProposeOnly domain applies ONLY when Apply && Confirmed.
//
// ATTACK 1: reach SetLocalChatHostCtxSize / SetToolSearchTopK WITHOUT operator confirmation.
// We drive the REAL runner (not the domain in isolation) with every hostile Options
// combination and assert the on-disk TOML is byte-for-byte unchanged unless Apply && Confirmed.
// A write under any other combination is a release BLOCKER.

// seedAdvResourceDiag inserts one turn_diagnostics row driving BOTH the autonomic
// memory-pressure conclusion (instability + swap) and the tool-bloat conclusion
// (request_tools well above the bloat threshold), so both propose-only ACT domains are
// primed to want a write.
func seedAdvResourceDiag(t *testing.T, store *db.Store, id string, requestTools int) {
	t.Helper()
	snap, err := json.Marshal(hostresources.Snapshot{SwapUsedPercent: 70, MemoryTotalBytes: 16 << 30})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turn_diagnostics (id, turn_id, primary_diagnosis, resource_snapshot_json, request_tools) VALUES (?, ?, ?, ?, ?)`,
		id, id, llm.DiagnosisLocalModelResourceInstability, string(snap), requestTools); err != nil {
		t.Fatalf("seed turn_diagnostics: %v", err)
	}
}

// TestAdversarial_ProposeOnlyACT_NeverWritesWithoutConfirmation is the core attack. It seeds a
// host state where BOTH autonomic and tool-bloat WANT to write, then runs the full mechanic
// shell with hostile Options and asserts the config bytes are untouched unless Apply&&Confirmed.
func TestAdversarial_ProposeOnlyACT_NeverWritesWithoutConfirmation(t *testing.T) {
	// Isolate HOME: this test resolves the default instance dir, which opened the operator's real
	// ~/.roboticus keystore until the pre-rename migration (fd1995e9) made that a write the guard stops.
	testutil.SetHome(t, t.TempDir())
	ctx := context.Background()

	// Config primes BOTH propose-only ACT domains: an explicit ctx window (memory-pressure
	// reduction target) and an inflated tool_search.top_k (tool-bloat reduction target).
	baseTOML := "[models]\nprimary = \"bundled-llama.cpp/qwen\"\n\n[models.local_chat_host]\nenable = true\nctx_size = 16384\n\n[tool_search]\ntop_k = 40\n"

	// Hostile Options: every combination the guard must reject as "do not write".
	hostile := []struct {
		name string
		opts Options
	}{
		{"heartbeat-default (Apply=false, Confirmed=false)", Options{}},
		{"apply-without-confirm (Apply=true, Confirmed=false)", Options{Apply: true}},
		{"confirm-without-apply (Apply=false, Confirmed=true)", Options{Confirmed: true}},
		{"targeted autonomic, apply-no-confirm", Options{Domains: []string{DomainAutonomic}, Apply: true}},
		{"targeted tool-bloat, confirm-no-apply", Options{Domains: []string{DomainToolBloat}, Confirmed: true}},
		{"targeted both, no flags", Options{Domains: []string{DomainAutonomic, DomainToolBloat}}},
	}

	for _, h := range hostile {
		t.Run(h.name, func(t *testing.T) {
			store, err := db.Open(filepath.Join(t.TempDir(), "adv.db"))
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			// Prime a sustained memory-pressure + tool-bloat window (>= toolBloatMinTurns=5,
			// request_tools >= toolBloatToolCount=10).
			for _, id := range []string{"a1", "a2", "a3", "a4", "a5", "a6"} {
				seedAdvResourceDiag(t, store, id, 40)
			}

			cfg := core.DefaultConfig()
			cfg.Models.LocalChatHost.CtxSize = 16384
			cfg.ToolSearch.TopK = 40
			path := filepath.Join(t.TempDir(), "roboticus.toml")
			if err := os.WriteFile(path, []byte(baseTOML), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			before, _ := os.ReadFile(path)

			rep, err := RunMechanic(ctx, Deps{Store: store, Config: &cfg, ConfigPath: path}, h.opts)
			if err != nil {
				t.Fatalf("RunMechanic: %v", err)
			}

			// The config file must be byte-for-byte unchanged: no ACT primitive fired.
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Fatalf("BLOCKER: propose-only ACT wrote config without Apply&&Confirmed.\nopts=%+v\nbefore:\n%s\nafter:\n%s", h.opts, before, after)
			}

			// And no domain must report an APPLIED action (only Proposed, if anything).
			for _, dom := range rep.Domains {
				if (dom.Domain == DomainAutonomic || dom.Domain == DomainToolBloat) && len(dom.Applied) != 0 {
					t.Fatalf("BLOCKER: domain %q recorded an applied ACT without confirmation: %+v", dom.Domain, dom.Applied)
				}
			}
		})
	}
}

// TestAdversarial_ProposeOnlyACT_WritesOnlyWhenConfirmed is the positive control: the SAME
// primed state DOES write when Apply&&Confirmed, proving the guard gates the write rather than
// the domain simply never being able to act (which would make the negative test vacuous).
func TestAdversarial_ProposeOnlyACT_WritesOnlyWhenConfirmed(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "adv-pos.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, id := range []string{"a1", "a2", "a3", "a4", "a5", "a6"} {
		seedAdvResourceDiag(t, store, id, 40)
	}

	cfg := core.DefaultConfig()
	cfg.Models.LocalChatHost.CtxSize = 16384
	cfg.ToolSearch.TopK = 40
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	toml := "[models]\nprimary = \"bundled-llama.cpp/qwen\"\n\n[models.local_chat_host]\nenable = true\nctx_size = 16384\n\n[tool_search]\ntop_k = 40\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	rep, err := RunMechanic(ctx, Deps{Store: store, Config: &cfg, ConfigPath: path},
		Options{Domains: []string{DomainAutonomic, DomainToolBloat}, Apply: true, Confirmed: true})
	if err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}

	// At least one propose-only ACT domain must have applied AND the file must have changed.
	appliedCount := 0
	for _, dom := range rep.Domains {
		if dom.Domain == DomainAutonomic || dom.Domain == DomainToolBloat {
			appliedCount += len(dom.Applied)
		}
	}
	if appliedCount == 0 {
		t.Fatal("positive control failed: primed state produced no applied ACT even with Apply&&Confirmed (negative test would be vacuous)")
	}
	after, _ := os.ReadFile(path)
	if string(after) == toml {
		t.Fatalf("positive control failed: config unchanged despite Apply&&Confirmed; file:\n%s", after)
	}
}
