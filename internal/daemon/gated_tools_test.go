package daemon

import (
	"slices"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// TestEffectiveGatedTools_DefaultGatesEvaluate encodes the swarm D2 decision: when the
// browser runtime is enabled, browser_evaluate (arbitrary in-page JS) is approval-gated by
// default even if the operator did not list it; browser_click/type are NOT auto-gated.
func TestEffectiveGatedTools_DefaultGatesEvaluate(t *testing.T) {
	evalName := (&agenttools.BrowserEvaluateTool{}).Name()
	clickName := (&agenttools.BrowserClickTool{}).Name()

	t.Run("browser disabled: no auto-gate", func(t *testing.T) {
		cfg := &core.Config{}
		cfg.Approvals.GatedTools = []string{"pay_invoice"}
		got := effectiveGatedTools(cfg)
		if slices.Contains(got, evalName) {
			t.Fatalf("browser disabled must not auto-gate %s; got %v", evalName, got)
		}
		if !slices.Contains(got, "pay_invoice") {
			t.Fatalf("operator gated_tools dropped; got %v", got)
		}
	})

	t.Run("browser enabled: evaluate gated, click not", func(t *testing.T) {
		cfg := &core.Config{}
		cfg.Browser.Enabled = true
		got := effectiveGatedTools(cfg)
		if !slices.Contains(got, evalName) {
			t.Fatalf("browser enabled must default-gate %s; got %v", evalName, got)
		}
		if slices.Contains(got, clickName) {
			t.Fatalf("browser_click must NOT be auto-gated (approval fatigue); got %v", got)
		}
	})

	t.Run("no duplicate when operator already listed evaluate", func(t *testing.T) {
		cfg := &core.Config{}
		cfg.Browser.Enabled = true
		cfg.Approvals.GatedTools = []string{evalName}
		got := effectiveGatedTools(cfg)
		n := 0
		for _, g := range got {
			if g == evalName {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("expected %s exactly once, got %d in %v", evalName, n, got)
		}
	})
}
