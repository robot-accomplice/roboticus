package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchFiles_MultiWordFallbackMatchesWhenExactPhraseMisses(t *testing.T) {
	dir := t.TempDir()
	note := filepath.Join(dir, "ideas.md")
	content := "line one\nPassive revenue streams for compute funding\nAnother note about money\n"
	if err := os.WriteFile(note, []byte(content), 0o600); err != nil {
		t.Fatalf("write note: %v", err)
	}

	tctx := &Context{Workspace: dir}
	tool := &SearchFilesTool{}
	res, err := tool.Execute(context.Background(), `{"query":"revenue money funding"}`, tctx)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "multi-term fallback") {
		t.Fatalf("expected multi-term fallback header, got %q", res.Output)
	}
	// Line matching 2 terms ("revenue" + "funding") should rank ahead of 1-term line ("money").
	idx2 := strings.Index(res.Output, "Passive revenue streams")
	idx1 := strings.Index(res.Output, "Another note about money")
	if idx2 < 0 || idx1 < 0 || idx2 > idx1 {
		t.Fatalf("expected 2-term hit before 1-term hit, got:\n%s", res.Output)
	}
}

func TestListDirectory_CapsEntriesAndPaginates(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 8; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte("x"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
	}

	tctx := &Context{Workspace: dir, ListDirectoryMaxEntries: 3}
	tool := &ListDirectoryTool{}
	res, err := tool.Execute(context.Background(), `{}`, tctx)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "showing 1-3 of 8 entries") {
		t.Fatalf("expected pagination hint, got:\n%s", res.Output)
	}

	res2, err := tool.Execute(context.Background(), `{"offset":6,"limit":5}`, tctx)
	if err != nil {
		t.Fatalf("Execute page 2: %v", err)
	}
	if !strings.Contains(res2.Output, "f06.txt") || !strings.Contains(res2.Output, "f07.txt") {
		t.Fatalf("expected remaining entries, got:\n%s", res2.Output)
	}
	if strings.Contains(res2.Output, "showing ") {
		t.Fatalf("final page should not emit truncation hint, got:\n%s", res2.Output)
	}
}

func TestReadFile_CapsBytesAndSupportsLinePagination(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := 1; i <= 50; i++ {
		lines = append(lines, fmt.Sprintf("line-%02d: %s", i, strings.Repeat("a", 30)))
	}
	fp := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(fp, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	tctx := &Context{Workspace: dir, ReadFileMaxBytes: 200}
	tool := &ReadFileTool{}
	res, err := tool.Execute(context.Background(), `{"path":"big.txt"}`, tctx)
	if err != nil {
		t.Fatalf("Execute default cap: %v", err)
	}
	if !strings.Contains(res.Output, "truncated at") {
		t.Fatalf("expected truncation hint, got:\n%s", res.Output)
	}

	resPage, err := tool.Execute(context.Background(), `{"path":"big.txt","offset":10,"limit":3}`, tctx)
	if err != nil {
		t.Fatalf("Execute paginated: %v", err)
	}
	if !strings.Contains(resPage.Output, "line-10:") || !strings.Contains(resPage.Output, "line-12:") || strings.Contains(resPage.Output, "line-13:") {
		t.Fatalf("unexpected paginated slice:\n%s", resPage.Output)
	}
	if !strings.Contains(resPage.Output, "showing lines 10-12 of 50") {
		t.Fatalf("expected line pagination hint, got:\n%s", resPage.Output)
	}
}
