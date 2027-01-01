package models

// v1.4.0 ADVERSARIAL point-tests (release gate). Written by the Adversarial swarm role to BREAK
// the new model-selection + model-remove routing guards before release. Each test states the
// attack, drives the REAL exported path, and asserts the guard holds. A RED here is a release
// BLOCKER. Touches no production code.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// ATTACK 2 — Model-remove must FAIL LOUD when asked to remove the sole primary with no fallback:
// stranding routing (empty primary + empty chain) would silently break every future turn. The
// removal must be REJECTED and the config left UNCHANGED (still routable).
func TestAdversary_RemovePrimary_NoFallback_FailsLoudNoStrand(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"only-model\"\nfallbacks = []\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	withModelsRemoveConfig(t, configPath)

	// Drive the core path directly (the command's resolver would map "only-model" to itself).
	_, err := core.RemoveModelFromRouting(context.Background(), nil, "only-model")
	if err == nil {
		t.Fatal("BLOCKER: removing the sole primary with no fallback succeeded — routing stranded")
	}
	if !strings.Contains(err.Error(), "no fallbacks to promote") {
		t.Fatalf("expected explicit fail-loud reason, got: %v", err)
	}
	// Config must be UNTOUCHED — still routable.
	cfg, lerr := core.LoadConfigFromFile(configPath)
	if lerr != nil {
		t.Fatalf("load config: %v", lerr)
	}
	if cfg.Models.Primary != "only-model" {
		t.Fatalf("BLOCKER: primary mutated to %q after a rejected removal", cfg.Models.Primary)
	}
}

// ATTACK 2b — a removal request for a model NOT present must not remove the WRONG model. An
// adversarial near-miss / traversal-y / metacharacter name must return not-found and leave the
// real routing chain fully intact (no accidental primary or fallback deletion).
func TestAdversary_RemoveWrongModel_NeverStripsRealChain(t *testing.T) {
	hostile := []string{
		"../primary-model",
		"primary-model\x00",
		"primary-model; rm -rf /",
		"PRIMARY-MODEL",           // case variance
		"primary-model ",          // trailing space (TrimSpace makes this the real one — see note)
		strings.Repeat("x", 4096), // extreme length
		"'; DROP TABLE models;--", // SQL-ish
		"$(whoami)",               // shell substitution
		"primary-model\nfb-1",     // newline injection
	}
	for _, name := range hostile {
		configPath := filepath.Join(t.TempDir(), "roboticus.toml")
		if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\", \"fb-2\"]\n"), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		withModelsRemoveConfig(t, configPath)

		_, err := core.RemoveModelFromRouting(context.Background(), nil, name)
		cfg, lerr := core.LoadConfigFromFile(configPath)
		if lerr != nil {
			t.Fatalf("load config after remove(%q): %v", name, lerr)
		}
		// "primary-model " trims to the REAL primary — a legitimate removal that promotes fb-1.
		// Every OTHER hostile name is a non-match and must be a no-op not-found.
		if strings.TrimSpace(name) == "primary-model" {
			if err != nil {
				t.Errorf("trimmed-real-name %q unexpectedly errored: %v", name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("BLOCKER: hostile name %q was accepted as a removal (should be not-found)", name)
		}
		if cfg.Models.Primary != "primary-model" {
			t.Errorf("BLOCKER: primary stripped to %q by hostile name %q", cfg.Models.Primary, name)
		}
		if len(cfg.Models.Fallback) != 2 {
			t.Errorf("BLOCKER: fallbacks mutated to %v by hostile name %q", cfg.Models.Fallback, name)
		}
	}
}

// ATTACK 2c — a model that is BOTH the primary AND a duplicate fallback entry must be removed
// from EVERYWHERE, never left routing via the fallback list (the "purge every occurrence" guard).
func TestAdversary_RemovePrimaryThatIsAlsoFallback_FullyPurged(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	// dup-model is primary AND appears in fallbacks; keep-model is a surviving fallback.
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"dup-model\"\nfallbacks = [\"dup-model\", \"keep-model\"]\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	withModelsRemoveConfig(t, configPath)

	if _, err := core.RemoveModelFromRouting(context.Background(), nil, "dup-model"); err != nil {
		t.Fatalf("remove dup primary+fallback: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Models.Primary == "dup-model" {
		t.Fatal("BLOCKER: removed model still the primary")
	}
	for _, fb := range cfg.Models.Fallback {
		if fb == "dup-model" {
			t.Fatal("BLOCKER: removed model still routing via a fallback entry")
		}
	}
	if cfg.Models.Primary != "keep-model" {
		t.Fatalf("expected keep-model promoted, got primary=%q fallbacks=%v", cfg.Models.Primary, cfg.Models.Fallback)
	}
}

// ATTACK — whichllm arg builder must not let an adversarial budget (negative / zero) produce a
// non-positive --vram, and must place passthrough flags AFTER the fixed args (no arg-vector
// injection ahead of the pinned package spec). Pure/deterministic; no exec.
func TestAdversary_WhichLLMArgs_BudgetClampedNoInjection(t *testing.T) {
	for _, budget := range []int{-1, 0, -999999} {
		args := whichllmArgs(budget, nil)
		// args[0] must remain the pinned package spec — never displaced by a crafted budget.
		if len(args) < 3 || args[0] != "whichllm@latest" || args[1] != "--vram" {
			t.Fatalf("BLOCKER: arg vector malformed for budget %d: %v", budget, args)
		}
		if args[2] != "1" {
			t.Errorf("budget %d not clamped to positive; got --vram %q", budget, args[2])
		}
	}
	// Passthrough is appended after the fixed args (cannot inject ahead of the package spec).
	args := whichllmArgs(8, []string{"--fit", "gpu", "; rm -rf /"})
	if args[0] != "whichllm@latest" {
		t.Fatalf("BLOCKER: passthrough displaced the package spec: %v", args)
	}
	if args[len(args)-1] != "; rm -rf /" {
		t.Fatalf("passthrough not appended verbatim at the tail (exec.Command passes args without a shell, so this is inert): %v", args)
	}
}
