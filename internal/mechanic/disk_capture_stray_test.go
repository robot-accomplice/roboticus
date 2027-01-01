package mechanic

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
)

// Stranded media-capture scratch dirs are the first reclaim class that lives
// OUTSIDE the instance tree, which is why nothing had ever seen them: every other
// class scans a path the instance owns. camera, video and voice each create one
// per capture and remove it on completion, so a surviving one is evidence its
// process died holding it.

func mkCaptureDir(t *testing.T, root, name string, age time.Duration, contents map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	for f, body := range contents {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	stamp := time.Now().Add(-age)
	if err := os.Chtimes(dir, stamp, stamp); err != nil {
		t.Fatalf("chtimes %s: %v", dir, err)
	}
	return dir
}

// WHY THE AGE FLOOR EXISTS: a capture that is running RIGHT NOW owns a directory
// that looks identical to a stray. Reclaiming it would delete the frames out from
// under a live ffmpeg. The floor is the only thing separating the two, so it must
// be a strict boundary, not an approximation.
func TestGatherStrandedCaptureDirs_SparesTheCaptureStillRunning(t *testing.T) {
	root := t.TempDir()
	fresh := mkCaptureDir(t, root, core.CaptureTempPrefix+"camera-live", time.Minute, nil)
	stale := mkCaptureDir(t, root, core.CaptureTempPrefix+"camera-dead", 48*time.Hour,
		map[string]string{"frame.png": "0123456789"})

	got, err := gatherStrandedCaptureDirs(root, 24*time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want exactly the stranded dir, got %d entries: %+v", len(got), got)
	}
	if got[0].Path != stale {
		t.Fatalf("reclaimed %q, want the stale dir %q", got[0].Path, stale)
	}
	if !got[0].IsDir {
		t.Error("a capture scratch dir must be marked IsDir so apply uses RemoveAll, not Remove")
	}
	if got[0].SizeBytes != 10 {
		t.Errorf("size = %d, want the tree's 10 bytes (the report's reclaim total must be real)", got[0].SizeBytes)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("the live capture dir must be untouched by a scan: %v", err)
	}
}

// WHY: the system temp area belongs to the whole machine, not to us. A sweep
// there must touch only what this framework created, or the mechanic becomes a
// hazard to every other program on the box.
func TestGatherStrandedCaptureDirs_TouchesNothingItDidNotCreate(t *testing.T) {
	root := t.TempDir()
	mkCaptureDir(t, root, "some-other-program-cache", 72*time.Hour, nil)
	mkCaptureDir(t, root, "roboticus", 72*time.Hour, nil) // prefix-adjacent, not ours
	if err := os.WriteFile(filepath.Join(root, core.CaptureTempPrefix+"loose-file"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	got, err := gatherStrandedCaptureDirs(root, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("only prefixed DIRECTORIES are candidates; got %+v", got)
	}
}

func TestGatherStrandedCaptureDirs_MissingTempRootIsNotAnError(t *testing.T) {
	got, err := gatherStrandedCaptureDirs(filepath.Join(t.TempDir(), "absent"), time.Hour, time.Now())
	if err != nil || got != nil {
		t.Fatalf("a missing temp root yields no candidates and no error; got %+v, %v", got, err)
	}
}

// THE GATE. The reclaim sweep and the capture creators must agree on the prefix
// BY CONSTRUCTION. Each subsystem used to call os.MkdirTemp with its own
// hand-written name; a sweep would then be a second hand-written list of the same
// names, drifting the first time a subsystem added a capture path -- and the
// resulting stray is invisible, because it lives outside every instance-tree
// scan. This walks the capture packages' ASTs so a reintroduced raw MkdirTemp
// fails the build rather than silently escaping the sweep.
func TestCapturePackages_UseTheSingleSourcedTempDirHelper(t *testing.T) {
	for _, pkg := range []string{"camera", "video", "voice"} {
		dir := filepath.Join("..", pkg)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(dir, name)
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "MkdirTemp" {
					return true
				}
				if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "os" {
					t.Errorf("%s calls os.MkdirTemp directly: use core.NewCaptureTempDir so the "+
						"directory carries core.CaptureTempPrefix and the mechanic's disk domain can "+
						"reclaim it when the capture crashes", path)
				}
				return true
			})
		}
	}
}
