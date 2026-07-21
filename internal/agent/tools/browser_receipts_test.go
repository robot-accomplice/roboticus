package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/browser"
)

type screenshotStubBrowser struct{ data string }

func (b *screenshotStubBrowser) Start() error          { return nil }
func (b *screenshotStubBrowser) CurrentRefs() []string { return nil }
func (b *screenshotStubBrowser) CurrentURL() string    { return "" }
func (b *screenshotStubBrowser) Execute(_ context.Context, a *browser.BrowserAction) browser.ActionResult {
	if a.Kind == browser.ActionScreenshot {
		return browser.ActionResult{Success: true, Data: json.RawMessage(`{"data":"` + b.data + `"}`)}
	}
	return browser.ActionResult{Success: true}
}

// TestCaptureActuationReceipt pins the receipt behavior: a successful stage-changing action writes a
// durable, viewable PNG under <workspace>/receipts so a stage (e.g. a submitted application) is provable
// after the fact. Best-effort: no workspace means no receipt and never an error.
func TestCaptureActuationReceipt(t *testing.T) {
	// A minimal valid 1x1 PNG, base64-encoded (as Page.captureScreenshot returns).
	pngB64 := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

	ws := t.TempDir()
	tctx := &Context{Workspace: ws, Browser: &screenshotStubBrowser{data: pngB64}}
	path := captureActuationReceipt(context.Background(), tctx, "click-ref e47 (submit)")
	if path == "" {
		t.Fatal("expected a receipt path for a successful action with a workspace + browser")
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("receipt file missing or empty: %v", err)
	}
	base := filepath.Base(path)
	if !strings.HasPrefix(base, "receipt-") || filepath.Ext(base) != ".png" {
		t.Errorf("receipt filename = %q, want receipt-*.png", base)
	}
	if filepath.Dir(path) != filepath.Join(ws, "receipts") {
		t.Errorf("receipt dir = %q, want %q", filepath.Dir(path), filepath.Join(ws, "receipts"))
	}

	// No workspace: best-effort no-op, never an error.
	if p := captureActuationReceipt(context.Background(), &Context{Browser: &screenshotStubBrowser{data: pngB64}}, "x"); p != "" {
		t.Errorf("no workspace must yield no receipt, got %q", p)
	}
}
