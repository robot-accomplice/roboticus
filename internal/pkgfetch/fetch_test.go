package pkgfetch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCopyEntryWithinBudget pins the zip-bomb guard: archive extraction debits a
// shared decompressed-byte budget and fails closed once a (possibly tiny) archive
// inflates past the cap.
func TestCopyEntryWithinBudget_FailsClosedOverBudget(t *testing.T) {
	budget := int64(10)
	var out bytes.Buffer
	if err := CopyEntryWithinBudget(&out, strings.NewReader(strings.Repeat("A", 50)), &budget); err == nil {
		t.Fatal("expected extract-cap error when a single entry exceeds the budget")
	}
}

func TestCopyEntryWithinBudget_DebitsAcrossEntries(t *testing.T) {
	budget := int64(20)
	var out bytes.Buffer
	if err := CopyEntryWithinBudget(&out, strings.NewReader("hello"), &budget); err != nil {
		t.Fatalf("within-budget copy failed: %v", err)
	}
	if out.String() != "hello" {
		t.Fatalf("content = %q, want hello", out.String())
	}
	if budget != 15 {
		t.Fatalf("budget after 5 bytes = %d, want 15", budget)
	}
	if err := CopyEntryWithinBudget(&out, strings.NewReader(strings.Repeat("B", 16)), &budget); err == nil {
		t.Fatal("expected cap error once cumulative output exceeds the budget")
	}
}

// TestFetchAndExtract_RejectsTarSymlink guards the link-rejection fix: a package
// archive containing a symlink (whose target safeArchiveTarget cannot validate)
// must be rejected, not silently skipped or extracted.
func TestFetchAndExtract_RejectsTarSymlink(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "app/manifest.toml", Mode: 0o644, Size: 5, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("hello"))
	_ = tw.WriteHeader(&tar.Header{Name: "app/evil", Linkname: "../../etc/passwd", Mode: 0o777, Typeflag: tar.TypeSymlink})
	_ = tw.Close()
	_ = gw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(buf.Bytes())
	}))
	defer srv.Close()

	_, cleanup, err := FetchAndExtract(context.Background(), srv.URL+"/x.tar.gz", "app", []string{"manifest.toml"})
	if cleanup != nil {
		cleanup()
	}
	if err == nil {
		t.Fatal("expected rejection of a tar archive containing a symlink")
	}
}
