package agent

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestChunkText(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		maxChars int
		wantMin  int // minimum chunks
		wantMax  int // maximum chunks
	}{
		{"short text", "hello world", 100, 1, 1},
		{"exact boundary", "hello", 5, 1, 1},
		{"needs splitting", "para one\n\npara two\n\npara three", 15, 2, 3},
		{"empty text", "", 100, 0, 1},
		{"single long paragraph", strings.Repeat("x", 200), 50, 1, 1}, // no paragraph breaks
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chunks := chunkText(tt.text, tt.maxChars)
			if len(chunks) < tt.wantMin {
				t.Errorf("got %d chunks, want >= %d", len(chunks), tt.wantMin)
			}
			if len(chunks) > tt.wantMax {
				t.Errorf("got %d chunks, want <= %d", len(chunks), tt.wantMax)
			}
		})
	}
}

func TestIngestDryRunUsesSharedOutputGrammar(t *testing.T) {
	configureAgentHumanOutput(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "note.md")
	if err := os.WriteFile(path, []byte("alpha\n\nbeta"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	oldDryRun, _ := ingestCmd.Flags().GetBool("dry-run")
	if err := ingestCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	t.Cleanup(func() {
		_ = ingestCmd.Flags().Set("dry-run", boolString(oldDryRun))
	})

	out := captureIngestStdout(t, func() {
		if err := ingestCmd.RunE(ingestCmd, []string{dir}); err != nil {
			t.Fatalf("ingest dry run: %v", err)
		}
	})

	for _, required := range []string{"Files", "Chunks", "Bytes", "Total Chunks", core.CLIRuleChar} {
		if !strings.Contains(out, required) {
			t.Fatalf("ingest output missing %q:\n%s", required, out)
		}
	}
}

func captureIngestStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = w
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close stdout writer: %v", err)
	}
	os.Stdout = old
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	return buf.String()
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
