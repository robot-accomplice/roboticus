package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fetch_asset closes the operator's real media-download gap: it saves a remote binary
// asset to the per-turn artifact dir via the SSRF-safe fetch hook, refuses an HTML
// masquerade and a content-type mismatch, and never writes outside the artifact dir.
func TestFetchAssetTool_Execute(t *testing.T) {
	dir := t.TempDir()
	tool := &FetchAssetTool{}
	tctx := &Context{
		DestinationRoot: dir,
		FetchAsset: func(_ context.Context, _ string, _ int64) (*FetchedAsset, error) {
			return &FetchedAsset{Data: []byte("\x89PNGfake"), ContentType: "image/png", Filename: "cat.png", SizeBytes: 8}, nil
		},
	}

	res, err := tool.Execute(context.Background(), `{"url":"https://x/cat.png"}`, tctx)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !strings.Contains(res.Output, "cat.png") || !strings.Contains(res.Output, "image/png") || !strings.Contains(res.Output, "sha256=") {
		t.Fatalf("output must report the saved file + content-type + sha256; got %q", res.Output)
	}
	if b, e := os.ReadFile(filepath.Join(dir, "cat.png")); e != nil || string(b) != "\x89PNGfake" {
		t.Fatalf("the asset must be written to the artifact dir; err=%v bytes=%q", e, b)
	}

	tctx.FetchAsset = func(_ context.Context, _ string, _ int64) (*FetchedAsset, error) {
		return &FetchedAsset{Data: []byte("<html>"), ContentType: "text/html", Filename: "page.html"}, nil
	}
	if res, _ = tool.Execute(context.Background(), `{"url":"https://x/page"}`, tctx); !strings.Contains(res.Output, "HTML page") {
		t.Fatalf("an HTML masquerade must be rejected, not saved; got %q", res.Output)
	}

	tctx.FetchAsset = func(_ context.Context, _ string, _ int64) (*FetchedAsset, error) {
		return &FetchedAsset{Data: []byte("x"), ContentType: "application/pdf", Filename: "d.pdf"}, nil
	}
	if res, _ = tool.Execute(context.Background(), `{"url":"https://x/d","expected_content_type":"image/"}`, tctx); !strings.Contains(res.Output, "not the expected") {
		t.Fatalf("a content-type mismatch must be surfaced; got %q", res.Output)
	}

	if res, _ = tool.Execute(context.Background(), `{"url":"https://x/y"}`, &Context{}); !strings.Contains(res.Output, "unavailable") {
		t.Fatalf("an unwired FetchAsset must degrade gracefully; got %q", res.Output)
	}

	// A hostile server-suggested filename must not escape the artifact dir.
	if got := sanitizeAssetFilename("../../etc/passwd", "https://x/f", "image/png"); strings.ContainsAny(got, "/\\") || strings.Contains(got, "..") {
		t.Fatalf("the filename must be a safe basename; got %q", got)
	}
}
