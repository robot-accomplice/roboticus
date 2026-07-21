package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const carbonylHelperEnv = "ROBOTICUS_CARBONYL_HELPER_PROCESS"

func TestCarbonylHelperProcess(t *testing.T) {
	if os.Getenv(carbonylHelperEnv) != "1" {
		return
	}
	fmt.Print("\033[38;5;16mExample Domain\033[0m\nThis domain is for use in documentation examples\n")
	os.Exit(0)
}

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
	// Availability depends on whether the executable exists on the host.
}

func TestBrowser_CarbonylSelectionFailsVisiblyWhenExecutableMissing(t *testing.T) {
	b := NewBrowser(BrowserConfig{Backend: BackendCarbonyl, CarbonylPath: filepath.Join(t.TempDir(), "missing-carbonyl")})
	err := b.Start()
	if err == nil {
		t.Fatal("expected carbonyl start to fail when executable is missing")
	}

	result := b.Execute(context.Background(), &BrowserAction{Kind: ActionReadPage})
	if result.Success || result.Error == "" {
		t.Fatalf("result = %#v, want visible backend failure", result)
	}
	if b.Status().LastFailure == "" {
		t.Fatalf("status should retain last backend failure")
	}
}

func TestBrowser_CarbonylExecutableBackendReadsRenderedPage(t *testing.T) {
	t.Setenv(carbonylHelperEnv, "1")
	b := NewBrowser(BrowserConfig{
		// Autonomous so the shadow actuation gate doesn't intercept the click before the backend's
		// own "does not support click" capability rejection (this test asserts the backend behavior).
		Mode:         "autonomous",
		Backend:      BackendCarbonyl,
		CarbonylPath: os.Args[0],
		CarbonylArgs: "-test.run=TestCarbonylHelperProcess",
	})
	if err := b.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !b.Status().Available || !b.Status().Running {
		t.Fatalf("status = %#v, want available running carbonyl backend", b.Status())
	}
	result := b.Execute(context.Background(), &BrowserAction{Kind: ActionNavigate, URL: "https://example.com"})
	if !result.Success {
		t.Fatalf("navigate result = %#v", result)
	}
	result = b.Execute(context.Background(), &BrowserAction{Kind: ActionReadPage})
	if !result.Success {
		t.Fatalf("read result = %#v", result)
	}
	var page PageContent
	if err := json.Unmarshal(result.Data, &page); err != nil {
		t.Fatalf("page data: %v", err)
	}
	if !strings.Contains(page.Text, "Example Domain") || strings.Contains(page.Text, "\x1b") {
		t.Fatalf("page text = %q", page.Text)
	}
	unsupported := b.Execute(context.Background(), &BrowserAction{Kind: ActionClick, Selector: "#x"})
	if unsupported.Success || !strings.Contains(unsupported.Error, "does not support click") {
		t.Fatalf("unsupported result = %#v", unsupported)
	}
}

func TestBrowser_CarbonylInstalledExecutableProof(t *testing.T) {
	if os.Getenv("ROBOTICUS_CARBONYL_EXECUTABLE_PROOF") != "1" {
		t.Skip("set ROBOTICUS_CARBONYL_EXECUTABLE_PROOF=1 to run against an installed carbonyl executable")
	}
	path := os.Getenv("ROBOTICUS_CARBONYL_PATH")
	if path == "" {
		path = "carbonyl"
	}
	b := NewBrowser(BrowserConfig{
		Backend:        BackendCarbonyl,
		CarbonylPath:   path,
		TimeoutSeconds: 8,
	})
	if err := b.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	result := b.Execute(context.Background(), &BrowserAction{Kind: ActionNavigate, URL: "https://example.com"})
	if !result.Success {
		t.Fatalf("navigate result = %#v", result)
	}
	var page PageContent
	if err := json.Unmarshal(result.Data, &page); err != nil {
		t.Fatalf("page data: %v", err)
	}
	if !strings.Contains(page.Text, "Example Domain") {
		t.Fatalf("page text did not include rendered content: %q", page.Text)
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
