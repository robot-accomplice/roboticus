package daemon

import (
	"slices"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// TestEffectiveGatedTools_DefaultGatesEvaluate encodes the swarm D2 decision: when the
// browser runtime is enabled, browser_evaluate (arbitrary in-page JS) joins the gated set by
// default (it blocks only under approvals.enabled=true) even if the operator did not list it; browser_click/type are NOT auto-gated.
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

// TestEffectiveGatedTools_DefaultGatesCameraCapture pins the fix for the false consent
// premise: camera_capture claims granted consent only when a call was actually confirmed, and
// reaching Execute means the operator approved this capture only if the tool is actually
// approval-gated and approvals.enabled=true. A RiskDangerous declaration alone routes through the per-turn authority
// engine, not a live per-call prompt, so without an auto-gate an already-elevated or
// injection-steered turn captures a photo with no confirmation. When the camera runtime is
// enabled, camera_capture must join the gated set from the camera flag alone.
func TestEffectiveGatedTools_DefaultGatesCameraCapture(t *testing.T) {
	cameraName := (&agenttools.CameraCaptureTool{}).Name()

	t.Run("camera disabled: no auto-gate", func(t *testing.T) {
		cfg := &core.Config{}
		if slices.Contains(effectiveGatedTools(cfg), cameraName) {
			t.Fatalf("camera disabled must not auto-gate %s", cameraName)
		}
	})

	t.Run("camera enabled: capture gated", func(t *testing.T) {
		cfg := &core.Config{}
		cfg.Camera.Enabled = true
		if !slices.Contains(effectiveGatedTools(cfg), cameraName) {
			t.Fatalf("camera enabled must default-gate %s so reaching Execute means the operator approved the capture", cameraName)
		}
	})

	t.Run("no duplicate when operator already listed camera_capture", func(t *testing.T) {
		cfg := &core.Config{}
		cfg.Camera.Enabled = true
		cfg.Approvals.GatedTools = []string{cameraName}
		n := 0
		for _, g := range effectiveGatedTools(cfg) {
			if g == cameraName {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("expected %s exactly once, got %d", cameraName, n)
		}
	})
}

// EA-R15: every calendar write runs through the approval gate. The tools refuse a call the gate did
// not clear, so a write tool missing from the gated set would be refused on every call; this pins
// that enabling the calendar puts all of them in the set.
func TestEffectiveGatedTools_GatesEveryCalendarWrite(t *testing.T) {
	cfg := &core.Config{}
	for _, name := range agenttools.CalendarWriteTools {
		if slices.Contains(effectiveGatedTools(cfg), name) {
			t.Fatalf("calendar disabled must not gate %s", name)
		}
	}
	cfg.Approvals.Enabled = true
	cfg.Channels.Calendar = &core.CalendarConfig{Enabled: true}
	got := effectiveGatedTools(cfg)
	for _, name := range agenttools.CalendarWriteTools {
		if !slices.Contains(got, name) {
			t.Fatalf("calendar enabled must gate %s; got %v", name, got)
		}
	}
}
