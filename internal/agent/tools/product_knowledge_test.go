package tools

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/productknowledge"
)

func TestProductKnowledgeToolSearchesSourceBackedDocs(t *testing.T) {
	svc, err := productknowledge.NewService(repoRootForProductTool(t))
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	tool := NewProductKnowledgeTool(svc)

	result, err := tool.Execute(context.Background(), `{"query":"How do I configure Roboticus mail with Proton Bridge?","limit":3}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(result.Output, "docs/wiki/Mail-And-Proton-Bridge.md") {
		t.Fatalf("expected source-backed mail citation:\n%s", result.Output)
	}
}

func TestProductKnowledgeToolReportsNoSourceForNonMatchingQuery(t *testing.T) {
	svc, err := productknowledge.NewService(repoRootForProductTool(t))
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	tool := NewProductKnowledgeTool(svc)

	result, err := tool.Execute(context.Background(), `{"query":"Hello Duncan, how are you?"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(result.Output, "no matching source was found") {
		t.Fatalf("expected narrow no-source result:\n%s", result.Output)
	}
}

func repoRootForProductTool(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime caller unavailable")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../../.."))
}
