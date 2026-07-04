package admin

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
)

// goshBinaryPath must resolve gosh's actual install location (GOBIN if set, else
// GOPATH/bin) so a successful `go install` is reported "repaired" by absolute path
// instead of punting "add it to PATH" -- the self-completing-repair intent.
func TestGoshBinaryPath(t *testing.T) {
	ctx := context.Background()
	name := "gosh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	// GOBIN set wins.
	runGOBIN := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 2 && args[0] == "env" && args[1] == "GOBIN" {
			return []byte("/custom/bin\n"), nil
		}
		return nil, fmt.Errorf("unexpected args %v", args)
	}
	if got, want := goshBinaryPath(ctx, "go", runGOBIN), filepath.Join("/custom/bin", name); got != want {
		t.Errorf("GOBIN set: got %q want %q", got, want)
	}

	// GOBIN empty -> GOPATH/bin.
	runGOPATH := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch {
		case len(args) == 2 && args[1] == "GOBIN":
			return []byte("\n"), nil
		case len(args) == 2 && args[1] == "GOPATH":
			return []byte("/home/u/go\n"), nil
		}
		return nil, fmt.Errorf("unexpected args %v", args)
	}
	if got, want := goshBinaryPath(ctx, "go", runGOPATH), filepath.Join("/home/u/go", "bin", name); got != want {
		t.Errorf("GOPATH fallback: got %q want %q", got, want)
	}

	// Unreadable env -> "" (caller falls back to the manual punt).
	runErr := func(_ context.Context, _ string, _ ...string) ([]byte, error) { return nil, fmt.Errorf("no go") }
	if got := goshBinaryPath(ctx, "go", runErr); got != "" {
		t.Errorf("unreadable env: got %q want empty", got)
	}
}
