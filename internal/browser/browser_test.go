package browser

import (
	"context"
	"encoding/json"
	"testing"
)

func TestNewBrowser(t *testing.T) {
	b := NewBrowser(BrowserConfig{Enabled: false})
	if b == nil {
		t.Fatal("should not be nil")
	}
}

func TestBrowser_IsRunning_Initially(t *testing.T) {
	b := NewBrowser(BrowserConfig{})
	if b.IsRunning() {
		t.Error("should not be running initially")
	}
}

func TestBrowser_Stop_NotRunning(t *testing.T) {
	b := NewBrowser(BrowserConfig{})
	err := b.Stop()
	if err != nil {
		t.Errorf("stop when not running should not error: %v", err)
	}
}

func TestBrowser_Execute_NotRunning(t *testing.T) {
	b := NewBrowser(BrowserConfig{})
	result := b.Execute(context.Background(), &BrowserAction{
		Kind: ActionNavigate,
		URL:  "https://example.com",
	})
	if result.Error == "" {
		t.Error("execute on stopped browser should return error")
	}
}

func TestBrowser_CDPUrl(t *testing.T) {
	b := NewBrowser(BrowserConfig{CDPPort: DefaultCDPPort})
	url := b.cdpURL("/json/version")
	if url == "" {
		t.Error("should return non-empty URL")
	}
}

func TestBrowserConfig_Defaults(t *testing.T) {
	cfg := BrowserConfig{
		Enabled:  true,
		Headless: true,
		CDPPort:  DefaultCDPPort,
	}
	if cfg.CDPPort != 9222 {
		t.Errorf("default CDP port = %d", cfg.CDPPort)
	}
}

func TestNewBrowser_NormalizesBackendSelection(t *testing.T) {
	b := NewBrowser(BrowserConfig{})
	if b.BackendName() != BackendNativeCDP {
		t.Fatalf("backend = %q, want %q", b.BackendName(), BackendNativeCDP)
	}

	b = NewBrowser(BrowserConfig{Backend: BackendCarbonyl})
	status := b.Status()
	if status.Backend != BackendCarbonyl {
		t.Fatalf("status backend = %q, want %q", status.Backend, BackendCarbonyl)
	}
	if status.Available {
		t.Fatalf("carbonyl should not be reported available before adapter verification")
	}
}

func TestBrowser_CarbonylSelectionFailsVisiblyWithoutNativeFallback(t *testing.T) {
	b := NewBrowser(BrowserConfig{Backend: BackendCarbonyl})
	err := b.Start()
	if err == nil {
		t.Fatal("expected carbonyl start to fail until adapter is verified")
	}

	result := b.Execute(context.Background(), &BrowserAction{Kind: ActionReadPage})
	if result.Success || result.Error == "" {
		t.Fatalf("result = %#v, want visible backend failure", result)
	}
	if b.Status().LastFailure == "" {
		t.Fatalf("status should retain last backend failure")
	}
}

func TestActionKind_Values(t *testing.T) {
	kinds := []ActionKind{ActionNavigate, ActionClick, ActionType, ActionScreenshot, ActionEvaluate}
	seen := make(map[ActionKind]bool)
	for _, k := range kinds {
		if seen[k] {
			t.Errorf("duplicate action kind: %v", k)
		}
		seen[k] = true
	}
}

func TestActionResult_Error(t *testing.T) {
	r := ActionResult{Error: "something failed"}
	if r.Error == "" {
		t.Error("should have error")
	}
}

func TestActionResult_Success(t *testing.T) {
	r := ActionResult{Success: true, Data: json.RawMessage(`"screenshot data"`)}
	if !r.Success {
		t.Error("should be success")
	}
}
