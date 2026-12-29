package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regression (#467): when the model guesses a slightly wrong filename (recorded:
// pipeline_turn_finalize.go instead of turn_finalize.go), read_file should suggest
// the closest sibling files in the same directory while preserving os.ErrNotExist
// and never hinting hidden dotfiles like .env.
func TestReadFileTool_ENOENTSuggestsClosestSiblings(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"turn_finalize.go",
		"turn_finalize_test.go",
		"pipeline_run.go",
		"unrelated.txt",
		".env",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("ok"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	tool := &ReadFileTool{}
	tctx := &Context{Workspace: dir}

	_, err := tool.Execute(context.Background(), `{"path":"pipeline_turn_finalize.go"}`, tctx)
	if err == nil {
		t.Fatal("expected ENOENT error for missing file")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error must wrap os.ErrNotExist, got %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "turn_finalize.go") {
		t.Errorf("expected closest match turn_finalize.go in error, got %q", msg)
	}
	if strings.Contains(msg, ".env") {
		t.Errorf("hidden dotfile .env must not be suggested for non-dotfile miss, got %q", msg)
	}

	// Missing parent directory degrades cleanly to plain ENOENT.
	_, err = tool.Execute(context.Background(), `{"path":"no_such_dir/foo.go"}`, tctx)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing parent dir, got %v", err)
	}
	if strings.Contains(err.Error(), "closest matches") {
		t.Errorf("missing parent dir must not claim closest matches, got %q", err.Error())
	}
}
