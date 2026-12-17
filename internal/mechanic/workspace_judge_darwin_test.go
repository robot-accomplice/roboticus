//go:build darwin

package mechanic

import (
	"io/fs"
	"syscall"
	"testing"
	"time"
)

type fakeStatInfo struct {
	flags uint32
}

func (f fakeStatInfo) Name() string       { return "note.md" }
func (f fakeStatInfo) Size() int64        { return 128 }
func (f fakeStatInfo) Mode() fs.FileMode  { return 0o600 }
func (f fakeStatInfo) ModTime() time.Time { return time.Now() }
func (f fakeStatInfo) IsDir() bool        { return false }
func (f fakeStatInfo) Sys() any           { return &syscall.Stat_t{Flags: f.flags} }

func TestIsCloudPlaceholder_DetectsDarwinDatalessFlag(t *testing.T) {
	if !isCloudPlaceholder(fakeStatInfo{flags: sfDataless}) {
		t.Fatal("expected SF_DATALESS file to be treated as cloud placeholder")
	}
	if isCloudPlaceholder(fakeStatInfo{flags: 0}) {
		t.Fatal("expected local file with flags=0 not to be treated as cloud placeholder")
	}
}
