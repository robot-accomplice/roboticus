package tools

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"
)

// hugeFileFS reports a file far over the limit and fails the test if its bytes are read.
type hugeFileFS struct {
	*mockFS
	t *testing.T
}

type hugeInfo struct{ name string }

func (h hugeInfo) Name() string       { return h.name }
func (h hugeInfo) Size() int64        { return 8 << 30 }
func (h hugeInfo) Mode() fs.FileMode  { return 0o644 }
func (h hugeInfo) ModTime() time.Time { return time.Time{} }
func (h hugeInfo) IsDir() bool        { return false }
func (h hugeInfo) Sys() any           { return nil }

func (h hugeFileFS) Stat(path string) (fs.FileInfo, error) { return hugeInfo{name: path}, nil }
func (h hugeFileFS) ReadFile(path string) ([]byte, error) {
	h.t.Errorf("ReadFile(%q) called on an 8 GiB file; the size check must come first", path)
	return nil, nil
}

// read_file and edit_file must refuse an oversized file from its size alone. Reading it first
// loads the whole file into daemon memory, so one tool call on a large log could exhaust the host.
func TestReadAndEditRefuseOversizedFileBeforeReadingIt(t *testing.T) {
	ws := t.TempDir()
	tctx := &Context{Workspace: ws, FS: hugeFileFS{mockFS: newMockFS(), t: t}}
	if _, err := (&ReadFileTool{}).Execute(context.Background(), `{"path": "huge.log"}`, tctx); err == nil || !strings.Contains(err.Error(), "exceeds 1MB") {
		t.Errorf("read_file err = %v, want the size refusal", err)
	}
	if _, err := (&EditFileTool{}).Execute(context.Background(), `{"path": "huge.log", "old_text": "a", "new_text": "b"}`, tctx); err == nil || !strings.Contains(err.Error(), "exceeds 1MB") {
		t.Errorf("edit_file err = %v, want the size refusal", err)
	}
}
